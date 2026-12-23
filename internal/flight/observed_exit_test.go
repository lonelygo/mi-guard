//go:build cgo

package flight

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

type applicationTraffic struct{ data mihomo.TrafficSnapshot }

func (a applicationTraffic) ActiveTraffic(context.Context) (mihomo.TrafficSnapshot, error) {
	return a.data, nil
}

func TestForegroundAppRoutesAreExactAndEphemeral(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := history.New(filepath.Join(dir, "ledger.json"), 5, 1)
	now := time.Now()
	for _, v := range []history.ExitObservation{
		{Group: "Stable", Node: "node → east", IP: "1.1.1.1", Country: "US", Colo: "IAD", At: now.Add(-time.Minute)},
		{Group: "General", Node: "node → east", IP: "8.8.8.8", Country: "US", At: now.Add(-time.Hour)},
		{Group: "Front", Node: "node → east", Chain: "tunnel", IP: "9.9.9.9", Country: "US", At: now},
	} {
		if err := store.RecordExit(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	sample := applicationTraffic{}
	err := json.Unmarshal([]byte(`{"connections":[
    {"id":"1","chains":["node → east","Stable","AI"],"rule":"RuleSet","rulePayload":"ai","metadata":{"type":"Tun","host":"api.private.example","destinationPort":443,"process":"Code Helper","processPath":"/Users/secret/Applications/Sample Code.app/Contents/Frameworks/Code Helper.app/Contents/MacOS/Code Helper"}},
    {"id":"2","chains":["node → east","General","Video"],"metadata":{"destinationIP":"8.8.8.8","process":"player","remoteDestination":"4.2.2.2"}},
    {"id":"3","chains":["node → east","Front","other"],"metadata":{"processPath":"/opt/private/bin/client"}},
    {"id":"4","chains":["node → east","other","Stable"]},
    {"id":"5","chains":["DIRECT","Stable"]},
    {"id":"6","chains":["node → east","Off","AI"]}]}`), &sample.data)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Groups: []config.Group{{Name: "Stable", Mode: config.GroupModeSelector}, {Name: "General", Mode: config.GroupModeSelector}, {Name: "Front", Chain: "tunnel"}}}
	m := New(cfg, sample)
	defer m.Close()
	for _, detail := range []bool{false, true} {
		var buf bytes.Buffer
		if err := m.Display(ctx, store, &buf, false, detail); err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{"secret", "/opt/private", "/Contents", "9.9.9.9", "processPath"} {
			if strings.Contains(buf.String(), value) {
				t.Fatalf("leaked %q: %s", value, &buf)
			}
		}
		for _, value := range []string{"api.private.example", "Sample Code", `"process":"client"`, `"ruleGroup":"ai"`, `"entryIP":"4.2.2.2"`, "1.1.1.1"} {
			if strings.Contains(buf.String(), value) != detail {
				t.Fatalf("wrong detail %q %t: %s", value, detail, &buf)
			}
		}
		var result Frame
		if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		for _, row := range result.Live {
			expected := detail && row.Chain == "AI → Stable → node → east"
			if expected != (row.ObservedExit != nil) || expected && (row.ObservedExit.IP != "1.1.1.1" || row.ObservedExit.Colo != "IAD") {
				t.Fatalf("wrong exit for %+v", row)
			}
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, file := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"api.private.example", "Sample Code", "Code Helper", "4.2.2.2"} {
			if bytes.Contains(raw, []byte(private)) {
				t.Fatalf("persisted %q", private)
			}
		}
	}
}

func TestForegroundExitAgeAndDirection(t *testing.T) {
	now := time.Now()
	key := exitKey{"Stable", "a"}
	cache := foregroundExits{byPath: map[exitKey]*observedExit{key: {IP: "1.1.1.1", At: now}}}
	for _, offset := range []time.Duration{-time.Second, 0, history.StabilityIPMaxAge, history.StabilityIPMaxAge + time.Second} {
		if (cache.lookup([]string{"a", "Stable", "AI"}, now.Add(offset)) != nil) != (offset >= 0 && offset <= history.StabilityIPMaxAge) {
			t.Fatal(offset)
		}
	}
	for _, hops := range [][]string{nil, {"a"}, {"Stable", "a"}, {"a", "A", "Stable"}, {"b", "Stable"}} {
		if cache.lookup(hops, now) != nil {
			t.Fatal(hops)
		}
	}
}

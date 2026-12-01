package flight

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

func TestLiveFlowAccounting(t *testing.T) {
	start := time.Now()
	m := New(config.Config{Groups: []config.Group{{Name: "Front", Chain: "Exit"}}}, unavailable{})
	defer m.Close()
	s := newLiveSession(m.managed)
	conn := func(id string, hops []string, at time.Time, up, down int64) mihomo.TrafficConnection {
		return mihomo.TrafficConnection{ID: id, Chains: hops, Start: at, Upload: up, Download: down}
	}
	frame := func(at time.Duration, up, down int64, conns ...mihomo.TrafficConnection) Frame {
		raw := mihomo.TrafficSnapshot{Upload: &up, Download: &down, Connections: conns}
		return m.projectFrame(start.Add(at), raw, nil, s)
	}
	link := func(a *liveActivity, name string) linkUsage {
		t.Helper()
		for _, usage := range a.Links {
			if usage.Name == name {
				return usage
			}
		}
		t.Fatalf("missing hop %q: %+v", name, a.Links)
		return linkUsage{}
	}
	old := start.Add(-time.Hour)
	front := conn("id-front", []string{"Leaf", "Leaf", "Front"}, old, 60, 100)
	direct := conn("id-direct", []string{"DIRECT"}, old, 50, 90)
	ordinary := conn("id-other", []string{"普通 → 完整组名"}, old, 3, 5)
	f := frame(0, 1000, 2000, front, direct, ordinary)
	if len(f.Live) != 3 || len(f.Activity.Connections) != 3 || f.Activity.Total.Active != 3 ||
		f.Activity.IntervalSeconds != 0 || f.Activity.Total.Observed != (volume{}) || !link(f.Activity, "Exit").Managed {
		t.Fatalf("first frame or managed idle link: %+v", f.Activity)
	}
	if link(f.Activity, "普通 → 完整组名").Active != 1 {
		t.Fatal("a literal arrow split a group name")
	}
	front.Upload += 7
	front.Download += 20
	inner := conn("id-inner", []string{"Other", "Front"}, start.Add(time.Second), 4, 11)
	inner.Metadata.Inbound = "Inner"
	f = frame(2*time.Second, 1030, 2090, front, inner, ordinary)
	a := f.Activity
	if a.IntervalSeconds != 2 || !a.CoreMeter || a.Total.Recent != (volume{30, 90}) || a.Total.Observed != a.Total.Recent {
		t.Fatalf("global core counters: %+v", a)
	}
	if usage := link(a, "Front"); usage.Active != 2 || usage.Observed != (volume{11, 31}) || usage.Recent != usage.Observed {
		t.Fatalf("wrong exact-hop usage across two paths: %+v", usage)
	}
	if link(a, "Leaf").Recent != (volume{7, 20}) || link(a, "DIRECT").Active != 0 {
		t.Fatal("repeated hop counted twice or closed connection remained active")
	}
	i := slices.IndexFunc(f.Live, func(row liveRow) bool { return row.Chain == "Front → Leaf → Leaf" })
	if i < 0 || f.Live[i].Recent == nil || *f.Live[i].Recent != (volume{7, 20}) ||
		!slices.ContainsFunc(a.Connections, func(c connectionDetail) bool { return c.RouteID == f.Live[i].ID && c.Recent == (volume{7, 20}) }) {
		t.Fatalf("connection and map route lost their current transfer: %+v", f.Live)
	}
	a = frame(3*time.Second, 1031, 2094).Activity
	if len(a.Connections) != 0 || link(a, "Front").Observed != (volume{11, 31}) || link(a, "Front").Recent != (volume{}) {
		t.Fatalf("closed connections changed accumulated usage: %+v", a)
	}
	offline := m.projectFrame(start.Add(4*time.Second), mihomo.TrafficSnapshot{}, errors.New("offline"), s)
	if offline.Online || offline.Activity != nil || len(offline.Live) != 0 {
		t.Fatal("offline screen retained live data")
	}
	a = frame(5*time.Second, 4500, 9500, front).Activity
	if a.IntervalSeconds != 0 || a.Total.Observed != (volume{31, 94}) || link(a, "Leaf").Recent != (volume{}) {
		t.Fatal("reconnection replayed the gap")
	}
	a = frame(6*time.Second, 1, 0, front).Activity
	if a.IntervalSeconds != 0 || a.Total.Recent != (volume{}) {
		t.Fatal("a core restart was presented as current traffic")
	}
}

func TestLiveFallbackOmitsInnerAndRebasesAfterLongGap(t *testing.T) {
	m := New(config.Config{}, unavailable{})
	defer m.Close()
	s := newLiveSession(nil)
	now := time.Now()
	conns := []mihomo.TrafficConnection{
		{ID: "outer", Start: now, Chains: []string{"Exit"}},
		{ID: "inner", Start: now, Chains: []string{"Front"}},
	}
	conns[1].Metadata.Inbound = "Inner"
	frame := func(at time.Duration) *liveActivity {
		return m.projectFrame(now.Add(at), mihomo.TrafficSnapshot{Connections: conns}, nil, s).Activity
	}
	frame(0)
	conns[0].Download, conns[1].Download = 10, 12
	a := frame(time.Second)
	if a.CoreMeter || a.Total.Recent.Down != 10 || a.Total.Active != 2 {
		t.Fatalf("double counted inner connection or hid its route: %+v", a)
	}
	conns[0].Download = 900
	a = frame(time.Minute)
	if a.IntervalSeconds != 0 || a.Total.Observed.Down != 10 {
		t.Fatal("backfilled a missed interval")
	}
	conns[0].Download = 20
	a = frame(time.Minute + time.Second)
	if a.Total.Recent.Down != 0 || a.Total.Observed.Down != 10 {
		t.Fatal("replayed a connection counter reset")
	}
}

func TestConnectionDetailsAreOptInAndReadOnly(t *testing.T) {
	const response = `{"connections":[{"id":"private-id","metadata":{"host":"sample.example","destinationIP":"203.0.113.7","network":"tcp","destinationPort":"443","process":"Browser","processPath":"/private/app","sourceIP":"10.0.0.77"},"chains":["node","ordinary"],"rule":"DomainSuffix","rulePayload":"private-rule","upload":7,"download":10},{"id":"ipv6","metadata":{"destinationIP":"2001:db8::1","destinationPort":53,"host":"https://user:pass@example.org/secret"},"chains":["DIRECT"],"rule":"GEOSITE","rulePayload":"test-service"},{"id":"ipv6-resolved","metadata":{"host":"v6.example","destinationIP":"2001:db8::2","destinationPort":8443},"chains":["DIRECT"]},{"id":"rules","metadata":{"destinationIP":"not-an-ip","remoteDestination":"198.51.100.9"},"chains":["ambiguous"],"rule":"RuleSet","rulePayload":"https://redacted.invalid/private-set"}]}`
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/connections" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(response))
	}))
	defer server.Close()
	m := New(config.Config{Groups: []config.Group{
		{Name: "Front", Chain: "node"},
		{Name: "First", Chain: "ambiguous"},
		{Name: "Second", Chain: "ambiguous"},
	}}, mihomo.New(server.URL, ""))
	defer m.Close()
	dir := t.TempDir()
	store := history.New(filepath.Join(dir, "ledger.json"), 5, 1)
	for _, detailed := range []bool{false, true} {
		var out bytes.Buffer
		if err := m.Display(context.Background(), store, &out, false, detailed); err != nil {
			t.Fatal(err)
		}
		body := out.String()
		for _, want := range []string{"sample.example:443", "[2001:db8::1]:53", "Browser", "DomainSuffix", `"ruleGroup":"test-service"`, `"resolvedDestination":"203.0.113.7:443"`, `"resolvedDestination":"[2001:db8::2]:8443"`, `"configuredFront":"Front"`, `"activity"`} {
			if strings.Contains(body, want) != detailed {
				t.Errorf("detail %s mode %v: %s", want, detailed, body)
			}
		}
		for _, secret := range []string{"private-id", "/private/app", "10.0.0.77", "private-rule", "user:pass", "redacted.invalid", "198.51.100.9"} {
			if strings.Contains(body, secret) {
				t.Errorf("unnecessary private field %s escaped", secret)
			}
		}
		for _, invalid := range []string{`"resolvedDestination":"[2001:db8::1]:53"`, `"configuredFront":"First"`, `"configuredFront":"Second"`, "not-an-ip"} {
			if strings.Contains(body, invalid) {
				t.Errorf("invalid or ambiguous detail %s escaped: %s", invalid, body)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("two displayed frames made %d controller requests", calls.Load())
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("foreground reader wrote to history directory: %v, %v", files, err)
	}
}

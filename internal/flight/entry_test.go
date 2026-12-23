package flight

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/mihomo"
)

type testEntryCountries struct{}

func (testEntryCountries) country(netip.Addr) string { return "HK" }

func TestEntryIPIsScopedToLiveRouteAndNotTheRecorder(t *testing.T) {
	m := Monitor{country: &countrySources{readers: []countryLookup{testEntryCountries{}}}, geoCache: make(map[netip.Addr]string)}
	var snapshot mihomo.TrafficSnapshot
	if err := json.Unmarshal([]byte(`{"connections":[
 {"id":"a","chains":["A","US"],"metadata":{"remoteDestination":"8.8.8.8:443","destinationIP":"9.9.9.9"},"download":10},
 {"id":"b","chains":["A","US"],"metadata":{"remoteDestination":"1.1.1.1","destinationIP":"9.9.9.9"},"download":11}
 ]}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f := m.projectFrame(now, snapshot, nil, newLiveSession(nil))
	if len(f.Live) != 2 || f.Live[0].ID == f.Live[1].ID {
		t.Fatalf("two same-country access IPs folded together: %+v", f.Live)
	}
	byID := map[string]string{}
	for _, r := range f.Live {
		if r.Entry == nil || r.Entry.ID != "HK" || r.ObservedExit != nil {
			t.Fatalf("misidentified peer: %+v", r)
		}
		byID[r.ID] = r.EntryIP
	}
	for _, c := range f.Activity.Connections {
		want := map[int64]string{10: "8.8.8.8", 11: "1.1.1.1"}[c.Bytes.Down]
		if byID[c.RouteID] != want {
			t.Fatalf("connection %#v entry = %q want %q", c, byID[c.RouteID], want)
		}
	}
	summary := m.projectFrame(now, snapshot, nil, nil)
	if len(summary.Live) != 1 || summary.Live[0].EntryIP != "" {
		t.Fatal("ordinary flight report retained IP detail")
	}
	prev := m.project(snapshot.Connections, false)
	snapshot.Connections[0].Download += 20
	buckets := deltas(prev, m.project(snapshot.Connections, false), now, now.Add(10*time.Second))
	if len(buckets) != 1 {
		t.Fatalf("unexpected buckets %+v", buckets)
	}
	for _, v := range []any{summary, buckets} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		for _, ip := range []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "entryIP"} {
			if strings.Contains(string(b), ip) {
				t.Fatalf("persisted IP detail %s", b)
			}
		}
	}
}

func TestEntryNeverGuessesFromDomainTargetOrDirect(t *testing.T) {
	m := Monitor{}
	for _, tc := range []struct{ leaf, peer, want string }{
		{"A", "[2606:4700:4700:0::1111]:443", "2606:4700:4700::1111"},
		{"A", "proxy.example", ""}, {"A", "127.0.0.1:7890", ""}, {"A", "198.18.0.1", ""},
		{"DIRECT", "1.1.1.1", ""}, {"COMPATIBLE", "1.1.1.1", ""}, {"REJECT", "1.1.1.1", ""}, {"", "1.1.1.1", ""},
	} {
		c := mihomo.TrafficConnection{ID: "x", Chains: []string{tc.leaf, "group"}}
		c.Metadata.Peer = tc.peer
		c.Metadata.Destination = "8.8.8.8"
		f := m.projectFrame(time.Now(), mihomo.TrafficSnapshot{Connections: []mihomo.TrafficConnection{c}}, nil, newLiveSession(nil))
		if r := f.Live[0]; r.EntryIP != tc.want || r.Entry != nil || r.ObservedExit != nil {
			t.Fatalf("case %+v got %+v", tc, r)
		}
	}
}

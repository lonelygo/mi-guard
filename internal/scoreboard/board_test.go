package scoreboard

import (
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

var end = time.Date(2026, 12, 16, 16, 0, 0, 0, time.UTC)

func fixture() Input {
	cfg := config.Config{Groups: []config.Group{{Name: "US", Mode: config.GroupModeSelector, GoogleCountry: "US"}, {Name: "warp", Mode: config.GroupModeChain, Chain: "tunnel", GoogleCountry: "US"}}}
	cfg.Speed.SweepBytes = 4096
	return Input{Config: cfg, From: end.Add(-7 * 24 * time.Hour), Until: end, Inventory: map[string]model.Proxy{
		"US":   {Type: "Selector", Now: "a", All: []string{"a", "b", "c", "d"}},
		"warp": {Type: "Selector", Now: "a", All: []string{"a"}},
		"a":    {Name: "a", Type: "Vless", Provider: "X"}, "b": {Name: "b", Type: "Trojan"}, "c": {Name: "c", Type: "Vless"}, "d": {Name: "d", Type: "Vless"},
	}}
}
func reading(minute int, node, ip, google string) history.ScoreEvent {
	at := end.Add(time.Duration(minute) * time.Minute)
	return history.ScoreEvent{Kind: history.ScoreExit, At: at, TraceAt: &at, Node: node, Group: "US", IP: ip, CF: "US", Google: google, Source: history.ScoreCurrent}
}
func node(t *testing.T, g Group, name string) Row {
	t.Helper()
	for _, n := range g.Nodes {
		if n.Name == name {
			return n
		}
	}
	t.Fatalf("no %s: %+v", name, g)
	return Row{}
}

func TestBoardDedupAndIndependentRegions(t *testing.T) {
	in := fixture()
	a := reading(-80, "a", "1.1.1.1", "CN")
	b := reading(-2, "b", "1.1.1.1", "US")
	u := reading(-3, "c", "8.8.8.8", "")
	u.Reason = "timeout"
	w := reading(-4, "a", "9.9.9.9", "IR")
	w.Group = "warp"
	w.Chain = "tunnel"
	in.History.Events = []history.ScoreEvent{u, a, b, w, reading(-5, "a", "1.1.1.1", "US"), reading(0, "a", "1.1.1.1", "IR")}
	in.Decisions = []history.Decision{{At: a.At, Group: "US", Candidates: []history.DecisionCandidate{
		{Node: "a", Google: &history.GoogleRegionObservation{At: a.At, Status: "observed", Country: "CN"}},
		{Node: "b", Google: &history.GoogleRegionObservation{At: a.At, Status: "observed", Country: "CN"}},
	}}}
	board := Build(in)
	if len(board.Groups) != 3 {
		t.Fatalf("direct, front and final must be separate: %+v", board)
	}
	g := board.Groups[0]
	if len(g.Nodes) != 4 || len(g.Addresses) != 2 || g.RecentIPs != 2 || g.MatchingIPs != 1 {
		t.Fatalf("summary: %+v", g)
	}
	r := node(t, g, "a")
	if r.Matched != 1 || r.Mismatched != 1 || r.Different != 1 || r.Streak != 1 || r.Status != "matched" || r.Changes != 1 {
		t.Errorf("a=%+v", r)
	}
	if r := node(t, g, "b"); r.Mismatched != 1 || r.Different != 0 || r.Unpaired != 1 {
		t.Errorf("unpaired evidence leaked: %+v", r)
	}
	if r := node(t, g, "c"); r.Unknown != 1 || r.Status != "unknown" || r.Mismatched != 0 {
		t.Fatal(r)
	}
	if r := node(t, g, "d"); r.Latest != nil || r.Status != "missing" || r.Related == nil {
		t.Fatal(r)
	}
	for _, ip := range g.Addresses {
		if ip.Name == "1.1.1.1" && (ip.Matched != 2 || ip.Mismatched != 1 || len(ip.Related) != 2 || ip.Compared != 3) {
			t.Fatal(ip)
		}
	}
	if node(t, board.Groups[1], "a").Status != "missing" || node(t, board.Groups[2], "a").Status != "mismatch" {
		t.Fatal("WARP front mixed with final")
	}
}
func TestSwitchNeedsTwoNearbyActiveObservations(t *testing.T) {
	in := fixture()
	sw := func(m int, a, b string) history.ScoreEvent {
		return history.ScoreEvent{Kind: history.ScoreSwitch, At: end.Add(time.Duration(m) * time.Minute), Group: "US", Before: a, Node: b, Source: "guard"}
	}
	candidate := reading(-18, "c", "1.1.1.1", "US")
	candidate.Source = history.ScoreCandidate
	in.History.Events = []history.ScoreEvent{reading(-85, "a", "1.1.1.1", "US"), sw(-80, "a", "b"), reading(-79, "b", "1.1.1.1", "US"), reading(-50, "b", "8.8.8.8", "US"), sw(-19, "b", "c"), candidate, sw(-16, "c", "a"), reading(-11, "a", "1.1.1.1", "US"), sw(-10, "a", "b"), reading(-8, "b", "8.8.8.8", "US")}
	in.Decisions = []history.Decision{{Group: "US", At: end.Add(-81 * time.Minute), Before: "a", After: "b", Action: "switched", Trigger: "hardFailure"}}
	g := Build(in).Groups[0]
	if g.Switches != 4 || g.Same != 1 || g.Changed != 1 || g.Unverified != 2 || g.Drifts != 1 {
		t.Fatalf("bad exit attribution: %+v", g)
	}
}
func TestSweepComparabilityStaleAndScope(t *testing.T) {
	in := fixture()
	p := in.Config.DownloadProfile(1, 4096)
	s := model.Sample{At: end.Add(-time.Hour), Kind: "sweep", Node: "a", Provider: "X", Scope: "front", Mbps: 20, Attempts: 2, LatencyMS: 120, Profile: p}
	in.Snapshot.Samples = []model.Sample{s}
	for _, v := range []string{"other-provider", "other-measurement", "other-path", "valid"} {
		copy := s
		copy.Mbps = 40
		copy.At = copy.At.Add(time.Minute)
		switch v {
		case "other-provider":
			copy.Provider = "Z"
		case "other-measurement":
			copy.Kind = "quick"
		case "other-path":
			copy.Scope = "chain:ss"
		}
		in.Snapshot.Samples = append(in.Snapshot.Samples, copy)
	}
	in.History.Events = []history.ScoreEvent{reading(-60*25, "a", "8.8.8.8", "US"), {Kind: history.ScoreSweep, Group: "US", Node: "a", At: s.At, Provider: "X", Mbps: 20, Target: p.Target, Bytes: 4096, DelayMS: 120}}
	in.History.Pulses = []history.ScorePulse{{Group: "US", Node: "a", Attempts: 10, Failures: 1, TotalMS: 900}, {Group: "warp", Chain: "tunnel", Node: "a", Attempts: 1, Failures: 1}}
	b := Build(in)
	g := b.Groups[0]
	r := node(t, g, "a")
	if r.Sweeps != 2 || r.Mbps != 30 || r.Pulses != 10 || r.PulseFailures != 1 || r.Status != "stale" || g.RecentIPs != 0 {
		t.Fatal(r)
	}
	if node(t, b.Groups[1], "a").Pulses != 0 || node(t, b.Groups[2], "a").Sweeps != 0 {
		t.Fatal("front metrics contaminated final or vice versa")
	}
}
func TestHistoricalBreakdownKeepsLastTraceSeparate(t *testing.T) {
	in := fixture()
	cf := reading(-181, "a", "1.1.1.1", "US")
	moved := reading(-102, "a", "8.8.8.8", "CN")
	moved.CF = "SG"
	in.History.Events = []history.ScoreEvent{cf, moved, {At: end.Add(-time.Minute), Kind: history.ScoreExit, Group: "US", Node: "a", Google: "US", Source: history.ScoreCandidate}}
	g := Build(in).Groups[0]
	a := node(t, g, "a")
	if a.Latest.IP != "" || a.LastTrace.IP != "8.8.8.8" || a.Countries["US"] != 2 || a.Countries["CN"] != 1 || a.Changes != 2 || a.CFChanges != 1 || g.MatchingIPs != 0 || g.RecentIPs != 1 {
		t.Fatalf("unpaired result changed the address grade: %+v", a)
	}
	if len(a.Bins) != 7 || a.Bins[6].Hit != 2 || a.Bins[6].Miss != 1 {
		t.Fatal(a.Bins)
	}
	in.From = end.Add(-24 * time.Hour)
	a = node(t, Build(in).Groups[0], "a")
	if len(a.Bins) != 24 || a.Bins[20].Hit != 1 || a.Bins[22].Miss != 1 || a.Bins[23].Hit != 1 {
		t.Fatal(a.Bins)
	}
}

func TestOnlyLiveDirectPhysicalNodesCanBeCopied(t *testing.T) {
	in := fixture()
	in.Inventory["b"] = model.Proxy{Name: "b", Type: "Selector", All: []string{"a"}}
	in.Inventory["c"] = model.Proxy{Name: "c", Type: "WireGuard", Dialer: "b"}
	in.Inventory["d"] = model.Proxy{Name: "d", Type: "Direct"}
	in.History.Events = []history.ScoreEvent{reading(-5, "b", "1.1.1.1", "US"), reading(-4, "gone", "8.8.8.8", "US")}
	g := Build(in).Groups[0]
	if len(g.Nodes) != 3 || !node(t, g, "a").Present || node(t, g, "b").Present || node(t, g, "gone").Present || g.RecentIPs != 0 {
		t.Errorf("non-leaf, removed or indirect proxy marked as direct: %v", len(g.Nodes))
	}
}

func TestLatestTraceDoesNotCarryOverAnEarlierVerdict(t *testing.T) {
	in := fixture()
	in.History.Events = []history.ScoreEvent{reading(-120, "a", "1.1.1.1", "US"), reading(-10, "a", "8.8.8.8", "")}
	r := node(t, Build(in).Groups[0], "a")
	if r.Status != "unknown" || r.Streak != 0 || r.Since != nil || r.Matched != 1 || r.LastTrace.IP != "8.8.8.8" {
		t.Fatal("old streak inferred for a new untested address")
	}
}

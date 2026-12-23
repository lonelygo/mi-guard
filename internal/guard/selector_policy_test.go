package guard

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/policy"
)

func TestPrimaryFollowsOnlyAfterCommitAndProbesExcluded(t *testing.T) {
	f, r := newDaemonFixture(t)
	group := config.Group{Name: "direct", Mode: config.GroupModeSelector, Follow: "warp", Exclude: "^c$"}
	r.Cfg.Groups = []config.Group{group}
	r.Cfg.Selection.SyncDirect = false
	ctx := context.Background()
	f.proxies["direct"] = model.Proxy{Name: "direct", Type: "Selector", Now: "a", All: []string{"a", "b", "c"}}
	got, err := r.ProbeCandidates(ctx, group.Name)
	if err != nil || !slices.Contains(got, "c") {
		t.Fatalf("probe %v %v", got, err)
	}
	choices, err := r.Candidates(ctx, group.Name)
	if err != nil || slices.Contains(choices, "c") {
		t.Fatalf("choices %v %v", choices, err)
	}
	target := BenchTarget{Group: group, Current: "a"}
	results, err := r.ApplyBenchTarget(ctx, target, []model.Sample{{Node: "c", Mbps: 100}, {Node: "b", Mbps: 50}})
	if err != nil || len(results) != 2 || !slices.Equal(f.writes, []string{"direct=b", "warp=b"}) {
		t.Fatalf("writes %v, results %+v err %v", f.writes, results, err)
	}
}

func TestHoldAndPauseDoNotActuate(t *testing.T) {
	f, r := newDaemonFixture(t)
	g := config.Group{Name: "direct", Mode: config.GroupModeSelector}
	r.Cfg.Groups = []config.Group{g}
	ctx := context.Background()
	if _, err := r.SetControl(ctx, g.Name, "a", "pause", 0, false); err == nil {
		t.Fatal("pause accepted a pin-only expected node")
	}
	for _, mode := range []string{"pin", "pause"} {
		ttl := time.Duration(0)
		expected := ""
		if mode == "pin" {
			expected = "a"
			ttl = time.Hour
		}
		if _, err := r.SetControl(ctx, g.Name, expected, mode, ttl, false); err != nil {
			t.Fatal(err)
		}
		result, err := r.applySelections(ctx, BenchTarget{Current: "a", Group: g, DecisionTrigger: "hardFailure"}, []model.Sample{{Node: "b", Mbps: 25}}, false)
		if err != nil || len(result) != 1 || result[0].Action != "skipped" || len(f.writes) != 0 {
			t.Fatalf("%s %+v %v %v", mode, result, err, f.writes)
		}
	}
	if _, err := r.SetControl(ctx, g.Name, "", "resume", 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Apply(ctx, g, "a", []model.Sample{{Node: "b", Mbps: 25}}); err != nil || len(f.writes) != 1 {
		t.Fatalf("resume: %v %v", err, f.writes)
	}
}

func TestManualChoiceBoundariesAndReset(t *testing.T) {
	_, r := newDaemonFixture(t)
	ctx := context.Background()
	g := config.Group{Name: "direct", Mode: config.GroupModeSelector, Exclude: "^blocked$"}
	r.Cfg.Selection.ManualBandwidthPct = 50
	r.Cfg.Selection.ManualLatencyPct = 150
	now := time.Now()
	if _, err := r.Store.RecordSelection(ctx, g.Name, "old", now, false); err != nil {
		t.Fatal(err)
	}
	if state, _ := r.Store.Control(g.Name); state.ManualNode != "" {
		t.Fatal("invented manual choice on startup")
	}
	if _, err := r.Store.RecordSelection(ctx, g.Name, "a", now.Add(time.Second), false); err != nil {
		t.Fatal(err)
	}
	ctrl, err := r.Store.Control(g.Name)
	if err != nil || ctrl.ManualNode != "a" {
		t.Fatalf("control %+v %v", ctrl, err)
	}
	for _, tc := range []struct {
		mbps float64
		ms   int
		want bool
	}{{50, 150, true}, {49, 150, false}, {50, 151, false}, {60, 149, true}} {
		s := daemonSample(r, "a", "sweep", tc.mbps)
		s.LatencyMS = tc.ms
		alt := daemonSample(r, "b", "sweep", 100)
		alt.LatencyMS = 100
		bad := daemonSample(r, "blocked", "sweep", 800)
		bad.LatencyMS = 1
		if got := r.manualInRange(s, alt); got != tc.want {
			t.Fatalf("within %v got %v", tc, got)
		}
		if list := automaticSamples(g, policy.LatencyGate{}, []model.Sample{s, bad, alt}); len(list) != 2 {
			t.Fatal(list)
		}
	}
	if _, err := r.Store.RecordSelection(ctx, g.Name, "b", now.Add(2*time.Second), true); err != nil {
		t.Fatal(err)
	}
	if state, _ := r.Store.Control(g.Name); state.ManualNode != "" {
		t.Fatalf("guard change kept preference %+v", state)
	}
}

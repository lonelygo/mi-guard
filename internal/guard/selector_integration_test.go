package guard

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/policy"
)

func manualRuntime(t *testing.T) (*controllerFixture, *daemonRuntime, config.Group) {
	t.Helper()
	f, r := newDaemonFixture(t)
	g := config.Group{Name: "direct", Mode: config.GroupModeSelector, Exclude: "^c$", Follow: "warp"}
	r.Cfg.Groups = []config.Group{g}
	r.Cfg.Selection.ManualBandwidthPct = 50
	r.Cfg.Selection.ManualLatencyPct = 150
	r.Cfg.Selection.SevereDropPct = 20
	r.Cfg.Selection.SlowConfirmations = 2
	r.Cfg.Schedule.RecheckDelay = time.Millisecond
	ctx := context.Background()
	if _, err := r.Store.RecordSelection(ctx, g.Name, "c", time.Now().Add(-time.Minute), true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.ObservePrimary(ctx, g.Name); err != nil {
		t.Fatal(err)
	}
	if !r.isManual(g.Name, "a") {
		t.Fatal("externally chosen node was not detected")
	}
	return f, &daemonRuntime{runner: r, groups: map[string]*groupRuntime{g.Name: {current: "a"}}}, g
}
func TestManualToleranceWithConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name             string
		initial, confirm float64
		latency, second  int
		checks           int
		switchNow        bool
	}{
		{"inclusive both", 50, 50, 150, 150, 0, false},
		{"bandwidth drop", 49, 48, 90, 100, 1, true},
		{"latency only", 88, 90, 151, 151, 1, true},
		{"latency recovers", 100, 100, 156, 149, 1, false},
		{"bandwidth recovers", 43, 50, 141, 140, 1, false},
		{"excluded fastest ignored", 81, 80, 130, 130, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d, g := manualRuntime(t)
			r := d.runner
			sample := func(name, kind string, speed float64, ms int) model.Sample {
				m := daemonSample(r, name, kind, speed)
				m.LatencyMS = ms
				return m
			}
			ctx := context.Background()
			checked := 0
			d.measureFn = func(_ context.Context, n, k string, _ int64) (model.Sample, error) {
				checked++
				return sample(n, k, tc.confirm, tc.second), nil
			}
			d.considerSlow(ctx, g, "a", []model.Sample{sample("a", "sweep", tc.initial, tc.latency), sample("b", "sweep", 100, 100), sample("c", "sweep", 500, 5)}, nil, policy.LatencyGate{})
			d.wg.Wait()
			if checked != tc.checks {
				t.Fatalf("confirmations=%d want %d", checked, tc.checks)
			}
			var writes []string
			if tc.switchNow {
				writes = []string{"direct=b", "warp=b"}
			}
			if !slices.Equal(writes, f.writes) {
				t.Errorf("writes=%v want %v", f.writes, writes)
			}
			if r.isManual(g.Name, "a") == tc.switchNow {
				t.Fatal("lost manual preference or did not clear it after confirmation")
			}
			events, err := r.Store.RecentDecisions(ctx, 5)
			if errors.Is(err, history.ErrAnalyticsUnavailable) {
				return
			}
			if err != nil || len(events) != 1 {
				t.Fatalf("decisions=%v %v", events, err)
			}
			if tc.switchNow && (events[0].Trigger != "manualTolerance" || !strings.Contains(events[0].Reason, "保留上限 150.00 ms")) {
				t.Fatalf("wrong trigger: %+v", events[0])
			}
			if !slices.ContainsFunc(events[0].Candidates, func(s history.DecisionCandidate) bool {
				return s.Node == "c" && s.Validation == "probeOnly" && s.Rank == 0
			}) {
				t.Fatal("lost probe-only evidence", events)
			}
		})
	}
}

func TestManualOverrideDuringRecheckCannotBeOverwritten(t *testing.T) {
	f, d, g := manualRuntime(t)
	r := d.runner
	ctx := context.Background()
	d.measureFn = func(_ context.Context, n, k string, _ int64) (model.Sample, error) {
		f.mu.Lock()
		v := f.proxies["direct"]
		v.Now = "c"
		f.proxies["direct"] = v
		f.mu.Unlock()
		return daemonSample(r, n, k, 15), nil
	}
	d.considerSlow(ctx, g, "a", []model.Sample{daemonSample(r, "a", "sweep", 10), daemonSample(r, "b", "sweep", 100)}, nil, policy.LatencyGate{})
	d.wg.Wait()
	if len(f.writes) > 0 || f.proxies["direct"].Now != "c" {
		t.Fatal(f.writes)
	}
}

func TestPinOptionAllowsOnlyHardFailureAndClearsOnManualOverride(t *testing.T) {
	f, d, g := manualRuntime(t)
	ctx := context.Background()
	r := d.runner
	if _, err := r.SetControl(ctx, g.Name, "stale", "pin", time.Hour, true); !errors.Is(err, ErrManualOverride) {
		t.Fatalf("stale pin=%v", err)
	}
	if _, err := r.SetControl(ctx, g.Name, "a", "pin", time.Hour, true); err != nil {
		t.Fatal(err)
	}
	for _, why := range []string{"countryRecovery", "manualTolerance", "slowConfirmation"} {
		result, err := r.applySelections(ctx, BenchTarget{Group: g, DecisionTrigger: why, Current: "a"}, []model.Sample{{Node: "b", Mbps: 75}}, false)
		if err != nil || len(result) == 0 || result[0].Action != "skipped" || len(f.writes) > 0 {
			t.Fatalf("%s %v %v", why, result, err)
		}
	}
	if err := d.recoverHard(ctx, g, "a"); err != nil || !slices.Equal(f.writes, []string{"direct=b", "warp=b"}) {
		t.Fatalf("recovery %v %v", f.writes, err)
	}
	c, err := r.Store.Control(g.Name)
	if err != nil || c.Mode != "" || c.ManualNode != "" {
		t.Fatal(c, err)
	}
	if _, err := r.SetControl(ctx, g.Name, "b", "pin", time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store.RecordSelection(ctx, g.Name, "a", time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if c, _ := r.Store.Control(g.Name); c.Mode != "" || c.ManualNode != "a" {
		t.Fatal(c)
	}
}
func TestFollowerUnavailableIsIndependentOfPrimary(t *testing.T) {
	for _, tc := range []string{"missing", "wrong member", "refused", "off"} {
		t.Run(tc, func(t *testing.T) {
			f, d, g := manualRuntime(t)
			switch tc {
			case "missing":
				delete(f.proxies, "warp")
			case "wrong member":
				p := f.proxies["warp"]
				p.All = []string{"a", "c"}
				f.proxies["warp"] = p
			case "refused":
				f.failOnSelection["warp"] = "b"
			case "off":
				g.Follow = ""
				d.runner.Cfg.Groups = []config.Group{g}
			}
			got, err := d.runner.applySelections(context.Background(), BenchTarget{Group: g, Current: "a"}, []model.Sample{{Node: "b", Mbps: 100}}, false)
			if err != nil || f.proxies[g.Name].Now != "b" || len(got) == 0 || got[0].Action != "switched" {
				t.Fatalf("%v %v %v", f.writes, got, err)
			}
			if tc == "off" {
				if len(got) != 1 || len(f.writes) != 1 {
					t.Fatal(got, f.writes)
				}
			} else if len(got) != 2 || got[1].Action != "skipped" {
				t.Fatal(got)
			}
		})
	}
}

func TestPreviouslyAutomaticExcludedNodeGetsAConfirmedAlternative(t *testing.T) {
	f, d, g := manualRuntime(t)
	ctx := context.Background()
	r := d.runner
	g.Exclude = "^(a|c)$"
	r.Cfg.Groups = []config.Group{g}
	if err := r.Store.SelectionOrigin(ctx, g.Name, "a", false); err != nil {
		t.Fatal(err)
	}
	d.measureFn = func(_ context.Context, n, k string, _ int64) (model.Sample, error) {
		return daemonSample(r, n, k, 700), nil
	}
	fresh := []model.Sample{daemonSample(r, "a", "sweep", 700), daemonSample(r, "b", "sweep", 30), daemonSample(r, "c", "sweep", 800)}
	d.considerSlow(ctx, g, "a", fresh, nil, policy.LatencyGate{})
	d.wg.Wait()
	if !slices.Equal(f.writes, []string{"direct=b", "warp=b"}) {
		t.Fatal(f.writes)
	}
}

func TestExcludedCurrentStillRespectsExplicitManualChoice(t *testing.T) {
	f, d, g := manualRuntime(t)
	g.Exclude = "^(a|c)$"
	d.runner.Cfg.Groups = []config.Group{g}
	fresh := []model.Sample{daemonSample(d.runner, "a", "sweep", 700), daemonSample(d.runner, "b", "sweep", 30)}
	d.considerSlow(context.Background(), g, "a", fresh, nil, policy.LatencyGate{})
	d.wg.Wait()
	if len(f.writes) != 0 {
		t.Fatal(f.writes)
	}
}

func TestProbeOnlyGroupNoFallbackOrSyntheticWinner(t *testing.T) {
	f, d, g := manualRuntime(t)
	g.Exclude = ".*"
	d.runner.Cfg.Groups = []config.Group{g}
	results := []model.Sample{daemonSample(d.runner, "a", "sweep", 12), daemonSample(d.runner, "b", "sweep", 100)}
	ctx := context.Background()
	nodes, err := d.runner.BenchCandidates(ctx, BenchTarget{Group: g, Type: "Selector"}, true)
	if err != nil || len(nodes) != 3 {
		t.Fatal(nodes, err)
	}
	got, err := d.runner.applySelections(ctx, BenchTarget{Group: g, Current: "a", Evidence: results}, results, true)
	if err != nil || len(got) != 1 || got[0].Action != "skipped" || !strings.Contains(got[0].Reason, "仅探测") || len(f.writes) > 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

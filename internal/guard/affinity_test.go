//go:build cgo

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
	"github.com/lonelygo/mi-guard/internal/probe"
)

const exampleExit = "2606:4700:4700::1111"

func withAffinity(t *testing.T) (*countryFixture, map[string]string) {
	t.Helper()
	f := newCountryFixture(t, "US")
	f.countries["b"] = "US"
	f.group.IPAffinity = "current"
	r := f.runner
	r.Cfg.Groups[0] = f.group
	r.Cfg.Speed.TraceURL = "https://trace.example.test/cdn-cgi/trace"
	r.Cfg.Selection.NearBestPct = 20
	r.Cfg.Selection.IPAffinityMaxAge = 30 * time.Minute
	addresses := map[string]string{"a": exampleExit, "b": "1.1.1.1", "c": exampleExit}
	r.exitCheck = func(ctx context.Context, url, trace string, duration time.Duration, check probe.RouteCheck) (probe.ExitResult, error) {
		f.mu.Lock()
		node := f.proxies["bench"].Now
		f.mu.Unlock()
		if addresses[node] == "" {
			return probe.ExitResult{}, errors.New("no trace")
		}
		return checkedExit(f.controllerFixture, r.Cfg.Mihomo.TestProxy, []string{"bench", node}, probe.ExitResult{IP: addresses[node], Country: "US", Colo: "IAD"}, nil)(ctx, url, trace, duration, check)
	}
	return f, addresses
}

func TestAffinityWithinBandAndNoEscape(t *testing.T) {
	for _, tc := range []struct {
		name  string
		speed float64
		want  string
	}{
		{"same address boundary", 80, "c"}, {"too slow", 79.99, "b"}, {"excluded", 96, "b"}, {"wrong region", 90, "b"}, {"unknown region", 90, "b"}, {"missing reference", 90, "b"}, {"same colo different address", 90, "b"}, {"unobserved", 95, "b"}, {"disabled", 95, "b"}, {"non-live", 90, "b"}, {"lower than floor", 91, "b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, addr := withAffinity(t)
			r := f.runner
			switch tc.name {
			case "disabled":
				r.Cfg.Groups[0].IPAffinity = ""
			case "excluded":
				r.Cfg.Groups[0].Exclude = "^c$"
			case "lower than floor":
				r.Cfg.Groups[0].MinMbps = 95
			case "missing reference":
				delete(addr, "a")
			case "unobserved":
				delete(addr, "c")
			case "same colo different address":
				addr["c"] = "8.8.8.8"
			case "wrong region":
				f.countries["c"] = "SG"
			case "unknown region":
				delete(f.countries, "c")
			case "non-live":
				f.failing["c"] = true
			}
			ctx := context.Background()
			data := []model.Sample{{Node: "b", Kind: "sweep", Mbps: 100}, {Node: "c", Kind: "sweep", Mbps: tc.speed}}
			results, err := r.applySelections(ctx, BenchTarget{Group: f.group, Current: "a", Evidence: data}, data, false)
			if err != nil || len(results) != 1 || results[0].After != tc.want || !slices.Equal(f.production(), []string{"direct=" + tc.want}) || f.proxies["bench"].Now != "a" {
				t.Fatalf("got %+v %v writes %v", results, err, f.writes)
			}
			if tc.want == "c" {
				ds, e := r.Store.RecentDecisions(ctx, 1)
				if e != nil || len(ds) != 1 || !strings.Contains(ds[0].Reason, "同 IP") || ds[0].Candidates[1].Rank != 2 || !ds[0].Candidates[1].Selected || strings.Contains(ds[0].Reason, exampleExit) {
					t.Fatalf("decision %v %v", ds, e)
				}
			}
		})
	}
}

func TestAffinityPeerIsReadOnlyAndScoped(t *testing.T) {
	f, addr := withAffinity(t)
	r := f.runner
	ctx := context.Background()
	ref := config.Group{Name: "stable", Mode: config.GroupModeSelector, GoogleCountry: "US", IPAffinity: "current"}
	r.Cfg.Groups = append(r.Cfg.Groups, ref)
	r.Cfg.Groups[0].IPAffinity = ref.Name
	f.proxies[ref.Name] = model.Proxy{Name: ref.Name, Type: "Selector", Now: "c", All: []string{"c"}}
	addr["a"] = "9.9.9.9"
	out, err := f.apply(ctx, "b", "c")
	if err != nil || len(out) != 1 || out[0].After != "c" || !slices.Equal(f.production(), []string{"direct=c"}) || f.proxies["stable"].Now != "c" {
		t.Fatalf("results %+v writes %v %v", out, f.writes, err)
	}
}

func TestAffinityStaleReferenceCannotControlRecovery(t *testing.T) {
	for _, when := range []time.Duration{-1 * time.Hour, 1 * time.Hour, -time.Minute} {
		f, _ := withAffinity(t)
		ctx := context.Background()
		if err := f.runner.Store.RecordExit(ctx, history.ExitObservation{Group: "direct", Node: "a", IP: exampleExit, Country: "US", At: time.Now().Add(when)}); err != nil {
			t.Fatal(err)
		}
		if err := f.runner.Store.RecordExit(ctx, history.ExitObservation{Group: "direct", Node: "c", IP: exampleExit, Country: "US", At: time.Now().Add(-time.Second)}); err != nil {
			t.Fatal(err)
		}
		data := []model.Sample{{Node: "b", Kind: "sweep", Mbps: 100}, {Node: "c", Kind: "sweep", Mbps: 95}}
		out, e := f.runner.applySelections(ctx, BenchTarget{Group: f.group, Current: "a", Evidence: data, DecisionTrigger: "hardFailure"}, data, false)
		want := "b"
		if when == -time.Minute {
			want = "c"
		}
		if e != nil || len(out) != 1 || out[0].After != want {
			t.Fatalf("ref age %v, got %+v %v", when, out, e)
		}
	}
}

func TestAffinityRechecksBothSidesBeforePromotion(t *testing.T) {
	for _, kind := range []string{"changed reference selector", "changed reference address", "changed candidate address", "missing candidate trace"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			f, addr := withAffinity(t)
			r := f.runner
			ref := config.Group{Name: "stable", Mode: config.GroupModeSelector, GoogleCountry: "US"}
			r.Cfg.Groups = append(r.Cfg.Groups, ref)
			r.Cfg.Groups[0].IPAffinity = ref.Name
			f.proxies[ref.Name] = model.Proxy{Name: ref.Name, Type: "Selector", Now: "a", All: []string{"a", "b"}}
			for _, row := range []history.ExitObservation{
				{Group: ref.Name, Node: "a", IP: exampleExit, At: time.Now().Add(-time.Minute)},
				{Group: "direct", Node: "c", IP: exampleExit, At: time.Now().Add(-time.Minute)},
			} {
				if err := r.Store.RecordExit(ctx, row); err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "changed candidate address":
				addr["c"] = "9.9.9.9"
			case "missing candidate trace":
				delete(addr, "c")
			}
			f.afterQuery = func(node string) {
				if node != "c" {
					return
				}
				switch kind {
				case "changed reference selector":
					f.mu.Lock()
					p := f.proxies[ref.Name]
					p.Now = "b"
					f.proxies[ref.Name] = p
					f.mu.Unlock()
				case "changed reference address":
					if err := r.Store.RecordExit(ctx, history.ExitObservation{Group: ref.Name, Node: "a", At: time.Now(), IP: "9.9.9.9"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			out, err := f.apply(ctx, "b", "c")
			if err != nil || len(out) != 1 || out[0].After != "b" || !slices.Equal(f.queries, []string{"c", "b"}) || !slices.Equal(f.production(), []string{"direct=b"}) || f.proxies["bench"].Now != "a" {
				t.Fatalf("out %+v %v queries %v writes %v", out, err, f.queries, f.writes)
			}
		})
	}
}

func TestAffinityWithOrdinarySelectorAndManualProtection(t *testing.T) {
	for _, kind := range []string{"ordinary", "pause", "pin", "manual request", "no downgrade on slowdown"} {
		t.Run(kind, func(t *testing.T) {
			f, _ := withAffinity(t)
			r := f.runner
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			f.group.GoogleCountry = ""
			r.Cfg.Groups[0] = f.group
			r.Cfg.Selection.GoogleCountry = nil
			var want = "c"
			evidence := []model.Sample{{Node: "b", Kind: "confirm", Mbps: 100}, {Node: "c", Kind: "confirm", Mbps: 92}}
			switch kind {
			case "pause", "pin":
				ctrl := history.Control{Mode: kind, Node: "a", Until: time.Now().Add(time.Hour)}
				if kind == "pause" {
					ctrl.Node = ""
					ctrl.Until = time.Time{}
				}
				if _, err := r.Store.UpdateControl(ctx, "direct", func(history.Control) history.Control { return ctrl }); err != nil {
					t.Fatal(err)
				}
				want = "a"
			case "manual request":
				_, err := r.SelectNode(ctx, ManualSelectionRequest{Group: "direct", ExpectedCurrent: "a", Node: "b"})
				if err != nil || !slices.Equal(f.production(), []string{"direct=b"}) {
					t.Fatal(err, f.writes)
				}
				return
			case "no downgrade on slowdown":
				evidence = append(evidence, model.Sample{Node: "a", Kind: "confirm", Mbps: 95})
				want = "a"
			}
			out, err := r.applySelections(ctx, BenchTarget{Group: f.group, Current: "a", Evidence: evidence, DecisionTrigger: "slowConfirmation"}, evidence, false)
			if err != nil || len(out) != 1 || out[0].After != want || len(f.queries) != 0 || f.proxies["bench"].Now != "a" {
				t.Fatalf("out %+v %v queries %v writes %v", out, err, f.queries, f.writes)
			}
			if want == "a" && (len(f.production()) > 0 || kind != "no downgrade on slowdown" && len(f.writes) > 0) {
				t.Fatalf("unexpected writes %v", f.writes)
			}
		})
	}
}

func TestAffinityCommitRequiresTwoFreshObservations(t *testing.T) {
	f, _ := withAffinity(t)
	r, ctx := f.runner, context.Background()
	at := time.Now().Add(-time.Minute)
	reference := history.ExitObservation{Group: "direct", Node: "a", At: at, IP: exampleExit}
	candidate := history.ExitObservation{Group: "direct", Node: "c", At: at, IP: exampleExit}
	plan := affinityPlan{reference: reference}
	save := func(row history.ExitObservation) {
		t.Helper()
		if err := r.Store.RecordExit(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	save(reference)
	if r.affinityStillMatches(ctx, plan, candidate) {
		t.Fatal("missing candidate accepted")
	}
	save(candidate)
	if !r.affinityStillMatches(ctx, plan, candidate) {
		t.Fatal("fresh pair rejected")
	}
	expired := candidate
	expired.At = at.Add(-time.Hour)
	if r.affinityStillMatches(ctx, plan, expired) {
		t.Fatal("expired candidate accepted")
	}
	save(history.ExitObservation{Group: "direct", Node: "c", At: time.Now(), IP: "1.1.1.1"})
	if r.affinityStillMatches(ctx, plan, candidate) {
		t.Fatal("superseded candidate accepted")
	}
}

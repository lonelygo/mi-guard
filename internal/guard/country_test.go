//go:build cgo

package guard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

type countryFixture struct {
	*controllerFixture
	runner     *Runner
	group      config.Group
	countries  map[string]string
	queries    []string
	alerts     []string
	events     []string
	afterQuery func(string)
}

func newCountryFixture(t *testing.T, required string) *countryFixture {
	t.Helper()
	controller, server := newControllerFixture(t)
	r := exitTestRunner(t, controller, server, false)
	group := config.Group{Name: "direct", Mode: config.GroupModeSelector, GoogleCountry: required}
	r.Cfg.Groups = []config.Group{group}
	r.Cfg.Selection.GoogleCountry = map[string]string{group.Name: required}
	r.Cfg.Speed.MonthlyBytes = 10 << 20
	r.Cfg.Speed.TraceURL = ""
	r.Cfg.Schedule.GoogleInterval = 30 * time.Minute
	r.Cfg.Schedule.GoogleRetry = time.Minute
	r.Cfg.Notifications.Region = true
	f := &countryFixture{controllerFixture: controller, runner: r, group: group, countries: map[string]string{"a": "CN", "b": "IR", "c": required, "chain": "CN"}}
	r.countryCheck = func(ctx context.Context, proxyURL string, timeout time.Duration, check probe.RouteCheck) (string, int64, error) {
		controller.mu.Lock()
		node := controller.proxies["bench"].Now
		controller.mu.Unlock()
		if proxyURL == "http://127.0.0.1:17988" {
			node = "chain"
		} else if proxyURL != r.Cfg.Mihomo.TestProxy {
			t.Errorf("unexpected Google route %q", proxyURL)
		}
		f.queries = append(f.queries, node)
		if f.afterQuery != nil {
			f.afterQuery(node)
		}
		if f.countries[node] == "" {
			return "", 17, context.DeadlineExceeded
		}
		return f.countries[node], 100, nil
	}
	r.NotifyEvent = func(kind, title, body, id string) {
		f.alerts = append(f.alerts, kind+" "+title+" "+body)
		f.events = append(f.events, id)
	}
	return f
}

func (f *countryFixture) apply(ctx context.Context, names ...string) ([]SelectionResult, error) {
	var samples []model.Sample
	for i, name := range names {
		samples = append(samples, model.Sample{Node: name, Kind: "bench", Mbps: float64(100 - 10*i)})
	}
	return f.runner.ApplyBenchTarget(ctx, BenchTarget{Group: f.group, Current: "a", Evidence: samples}, samples)
}

func (f *countryFixture) production() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []string
	for _, w := range f.writes {
		if !strings.HasPrefix(w, "bench=") {
			got = append(got, w)
		}
	}
	return got
}

func TestCountryBeforeWriteSkipsFasterMismatches(t *testing.T) {
	for _, country := range []string{"US", "SG"} {
		t.Run(country, func(t *testing.T) {
			f := newCountryFixture(t, country)
			f.afterQuery = func(node string) {
				if len(f.production()) != 0 {
					t.Fatal("production changed before proof", node)
				}
			}
			ctx := context.Background()
			out, err := f.apply(ctx, "b", "a", "c")
			if err != nil || len(out) != 1 || out[0].After != "c" || !slices.Equal(f.queries, []string{"b", "a", "c"}) ||
				!slices.Equal(f.production(), []string{"direct=c"}) || f.proxies["bench"].Now != "a" {
				t.Fatalf("out=%+v err=%v writes=%v probes=%v", out, err, f.writes, f.queries)
			}
			decisions, err := f.runner.Store.RecentDecisions(ctx, 1)
			if err != nil || len(decisions) != 1 {
				t.Fatal(err, decisions)
			}
			d := decisions[0]
			if d.ExpectedCountry != country || d.Candidates[0].Google.Country != "IR" || d.Candidates[1].Validation != "countryMismatch" ||
				d.Candidates[2].Google.Country != country || d.Candidates[2].ValidationOrder != 3 || !d.Candidates[2].Selected {
				t.Fatalf("decision %+v", d)
			}
			s, err := f.runner.Store.Snapshot(ctx)
			if err != nil || s.UsedBytes != 300 || s.PendingBytes != 0 || len(s.Samples) > 0 {
				t.Fatalf("ledger %+v %v", s, err)
			}
		})
	}
}

func TestCountryRejectionNoProductionWritesAndOneIncident(t *testing.T) {
	for _, tc := range []struct{ last, label string }{{"CN", "地区不符"}, {"", "未确认"}} {
		t.Run(tc.label, func(t *testing.T) {
			f := newCountryFixture(t, "US")
			f.countries["c"] = tc.last
			ctx := context.Background()
			for i := 0; i < 2; i++ {
				out, err := f.apply(ctx, "b", "a", "c")
				if err != nil || len(out) != 1 || out[0].Action != "skipped" || !strings.Contains(out[0].Reason, tc.label) ||
					len(f.production()) > 0 || f.proxies["bench"].Now != "a" || len(f.alerts) != 1 || !strings.HasPrefix(f.alerts[0], "region ") || f.events[0] == "" {
					t.Fatalf("attempt %d: %+v err=%v writes=%v alerts=%v", i, out, err, f.writes, f.alerts)
				}
			}
			f.countries["a"] = "US"
			out, err := f.apply(ctx, "a", "c", "b")
			if err != nil || len(out) != 1 || out[0].Action != "kept" || len(f.alerts) != 2 || !strings.Contains(f.alerts[1], "已恢复") {
				t.Fatalf("recovery = %+v %v alerts=%v", out, err, f.alerts)
			}
			f.countries["a"] = "CN"
			_, err = f.apply(ctx, "b", "a", "c")
			if err != nil || len(f.alerts) != 3 {
				t.Fatalf("second incident = %v, err=%v", f.alerts, err)
			}
		})
	}
}

func TestCountryGateDoesNotBorrowTraceOrOldEligibility(t *testing.T) {
	ctx := context.Background()
	f := newCountryFixture(t, "SG")
	f.runner.Cfg.Speed.TraceURL = "https://trace.example.test/cdn-cgi/trace"
	f.runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
		return probe.ExitResult{}, errors.New("trace offline")
	}
	out, err := f.apply(ctx, "b", "c")
	if err != nil || out[0].After != "c" {
		t.Fatalf("Trace failure blocked successful Google evidence: %v %v", out, err)
	}
	f.runner.Cfg.Speed.MonthlyBytes = 101
	out, err = f.runner.SelectNode(ctx, ManualSelectionRequest{Group: "direct", ExpectedCurrent: "c", Node: "a"})
	if !errors.Is(err, ErrCountryBlocked) || len(f.production()) != 1 || out[0].After != "c" {
		t.Fatalf("map quota denial %v %v %v", out, err, f.writes)
	}
	now := time.Now()
	proof := &history.GoogleRegionObservation{Status: history.GoogleRegionObserved, Country: "SG", At: now.Add(-31 * time.Second)}
	if countryPermits(proof, "SG", now) || countryPermits(nil, "SG", now) {
		t.Fatal("old or absent evidence authorized selection")
	}
}

func TestCountrySkipsNestedDialersAndKeepsExactSpecificChoice(t *testing.T) {
	f := newCountryFixture(t, "US")
	member := f.proxies["b"]
	member.Dialer = "outer"
	f.proxies["b"] = member
	ctx := context.Background()
	out, err := f.apply(ctx, "b", "c")
	if err != nil || len(out) != 1 || out[0].After != "c" || !slices.Equal(f.queries, []string{"c"}) {
		t.Fatalf("nested dialer %+v %v, probes %v", out, err, f.queries)
	}
	out, err = f.runner.SelectNode(ctx, ManualSelectionRequest{Group: "direct", ExpectedCurrent: "c", Node: "a"})
	if !errors.Is(err, ErrCountryBlocked) || len(out) != 1 || out[0].After != "c" || !slices.Equal(f.production(), []string{"direct=c"}) {
		t.Fatal("an explicit denial must not try another member", out, err, f.production())
	}
	events, err := f.runner.Store.RecentDecisions(ctx, 1)
	if err != nil || len(events) != 1 || events[0].After != "c" || events[0].Action != "skipped" || events[0].Candidates[0].Validation != "countryMismatch" {
		t.Fatalf("wrong manual rejection evidence %+v, %v", events, err)
	}
}

func TestCountrySameMemberPoolDeduplicatesFrontAndDirect(t *testing.T) {
	f := newCountryFixture(t, "SG")
	ctx := context.Background()
	front := config.Group{Name: "warp", Chain: "chain", Direct: "direct", GoogleCountry: "SG"}
	f.runner.Cfg.Groups = append(f.runner.Cfg.Groups, front)
	f.runner.Cfg.Selection.GoogleCountry["warp"] = "SG"
	t0 := time.Now()
	f.runner.countryAlert(ctx, front, "", "mismatch", t0, "front unavailable", "first", false)
	f.runner.countryAlert(ctx, f.group, "", "mismatch", t0.Add(time.Second), "direct unavailable", "second", false)
	f.runner.countryAlert(ctx, front, "chain", "mismatch", t0.Add(time.Second), "exit unavailable", "third", false)
	if !slices.Equal(f.events, []string{"first", "third"}) {
		t.Fatalf("alerts should share physical pools, never the final exit: %v", f.events)
	}
}

func TestCountryAbortsOnExternalChange(t *testing.T) {
	for _, key := range []string{"direct", "bench", "provider", "inventory"} {
		t.Run(key, func(t *testing.T) {
			f := newCountryFixture(t, "US")
			f.afterQuery = func(node string) {
				f.mu.Lock()
				defer f.mu.Unlock()
				switch key {
				case "direct", "bench":
					p := f.proxies[key]
					p.Now = "b"
					f.proxies[key] = p
				case "provider":
					p := f.proxies[node]
					p.Provider = "changed"
					f.proxies[node] = p
				case "inventory":
					p := f.proxies["direct"]
					p.All = append(p.All, "other")
					f.proxies["direct"] = p
				}
			}
			out, err := f.apply(context.Background(), "c", "b")
			if err == nil || len(f.production()) != 0 || len(f.queries) != 1 {
				t.Fatalf("unexpected drift write %+v %v %v", out, err, f.writes)
			}
		})
	}
}

func TestCountryPreflightUsesExactRouteAndIndependentWARP(t *testing.T) {
	f := newCountryFixture(t, "US")
	f.group = config.Group{Name: "warp", Mode: config.GroupModeChain, Chain: "chain", Direct: "direct", GeoProxy: "http://127.0.0.1:17988", ExpectedGeo: ".google.com", GoogleCountry: "US"}
	f.runner.Cfg.Groups = append(f.runner.Cfg.Groups, f.group)
	f.runner.Cfg.Selection.GoogleCountry["warp"] = "US"
	f.runner.Cfg.Speed.TraceURL = "https://trace.example.test/cdn-cgi/trace"
	f.runner.geoCheck = func(context.Context, config.Group, []string) (probe.GeoResult, error) {
		t.Fatal("legacy permissive domain gate invoked")
		return probe.GeoResult{}, nil
	}
	f.runner.exitCheck = func(ctx context.Context, p, u string, timeout time.Duration, check probe.RouteCheck) (probe.ExitResult, error) {
		f.mu.Lock()
		hops := []string{"bench", f.proxies["bench"].Now}
		f.mu.Unlock()
		if p == f.group.GeoProxy {
			hops = []string{"chain"}
		}
		return checkedExit(f.controllerFixture, p, hops, probe.ExitResult{IP: "1.1.1.1", Country: "US"}, nil)(ctx, p, u, timeout, check)
	}
	lookup := f.runner.countryCheck
	f.runner.countryCheck = func(ctx context.Context, p string, timeout time.Duration, check probe.RouteCheck) (string, int64, error) {
		if _, err := f.runner.exitCheck(ctx, p, f.runner.Cfg.Speed.TraceURL, timeout, check); err != nil {
			return "", 0, fmt.Errorf("route proof: %w", err)
		}
		return lookup(ctx, p, timeout, check)
	}
	ctx := context.Background()
	out, err := f.apply(ctx, "b", "c")
	if err != nil || len(out) != 1 || !slices.Equal(f.production(), []string{"warp=c"}) {
		t.Fatalf("warp = %+v, err=%v, writes=%v", out, err, f.writes)
	}
	observation, err := f.runner.observeCountry(ctx, f.group, "c", "c", true)
	if err != nil || observation.Google.Country != "CN" || observation.Chain != "chain" || f.proxies["direct"].Now != "a" {
		t.Fatalf("chain %+v %v", observation, err)
	}
	exits, err := f.runner.Store.LatestExits(ctx)
	if err != nil || len(exits) != 3 {
		t.Fatalf("direct/chain records %+v,err=%v", exits, err)
	}
}

//go:build cgo

package guard

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/probe"
)

func TestSurveyKeepsProductionAndAccountingSeparate(t *testing.T) {
	ctx := context.Background()
	f := newCountryFixture(t, "US")
	f.runner.Cfg.Speed.TraceURL = "https://example.invalid/trace"
	f.runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
		return probe.ExitResult{IP: "1.1.1.1", Country: "US", Colo: "IAD"}, nil
	}
	f.countries["b"] = ""
	survey, err := f.runner.Survey(ctx, f.group)
	if err != nil || survey.Checked != 3 || survey.Total != 3 || survey.Unknown != 1 || len(f.production()) != 0 || f.proxies["bench"].Now != "a" {
		t.Fatalf("result=%+v err=%v production=%v queries=%v", survey, err, f.production(), f.queries)
	}
	if !slices.Equal(f.queries, []string{"a", "b", "c"}) {
		t.Fatal(f.queries)
	}
	snapshot, err := f.runner.Store.ReadOnlySnapshot()
	if err != nil || snapshot.UsedBytes != 217 || snapshot.PendingBytes != 0 || len(snapshot.Selections) > 0 || len(f.alerts) != 0 {
		t.Fatalf("ledger=%+v alerts=%v err=%v", snapshot, f.alerts, err)
	}
	h, err := f.runner.Store.Scores(ctx, time.Now().Add(-time.Hour), time.Now())
	if err != nil || len(h.Events) != 3 {
		t.Fatalf("score=%+v, err=%v", h, err)
	}
	for _, e := range h.Events {
		if e.Source != history.ScoreSurvey || e.IP != "1.1.1.1" {
			t.Fatal(e)
		}
	}
	if watches, err := f.runner.Store.CountryWatches(); err != nil || len(watches) > 0 {
		t.Fatal("survey influenced active checks", watches, err)
	}
}

func TestSurveyOverBudgetStillAccountsAndCanReturnToHardLimit(t *testing.T) {
	ctx := context.Background()
	f := newCountryFixture(t, "US")
	f.runner.Cfg.Speed.TraceURL = "https://example.invalid/trace"
	f.runner.Cfg.Speed.MonthlyBytes = 1
	f.runner.Cfg.Speed.AllowOverBudget = true
	f.runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
		return probe.ExitResult{IP: "1.1.1.1", Country: "US", Colo: "IAD"}, nil
	}
	f.countries["b"] = ""
	survey, err := f.runner.Survey(ctx, f.group)
	if err != nil || survey.Checked != 3 || survey.Unknown != 1 || len(f.production()) != 0 {
		t.Fatalf("survey=%+v err=%v writes=%v", survey, err, f.writes)
	}
	f.runner.Cfg.Speed.AllowOverBudget = false
	if _, err := f.runner.Survey(ctx, f.group); !errors.Is(err, history.ErrBudget) || len(f.queries) != 3 {
		t.Fatalf("restored hard limit: queries=%v err=%v", f.queries, err)
	}
	snap, err := f.runner.Store.ReadOnlySnapshot()
	if err != nil || snap.UsedBytes != 217 || snap.PendingBytes != 0 {
		t.Fatalf("budget after two responses and a timeout: %+v err=%v", snap, err)
	}
}

func TestSurveyCannotActOnChainOrSpendPastBudget(t *testing.T) {
	f := newCountryFixture(t, "SG")
	ctx := context.Background()
	f.runner.Cfg.Speed.TraceURL = "https://example.invalid/trace"
	f.runner.Cfg.Speed.MonthlyBytes = 1
	bad := f.group
	bad.Mode = config.GroupModeChain
	bad.Chain = "warp"
	if _, err := f.runner.Survey(ctx, bad); err == nil {
		t.Fatal("survey accepted chain")
	}
	_, err := f.runner.Survey(ctx, f.group)
	if !errors.Is(err, history.ErrBudget) || len(f.writes) != 0 || len(f.queries) != 0 {
		t.Fatalf("over budget %v writes %v queries %v", err, f.writes, f.queries)
	}
}
func TestCandidateScoreWithoutIPDoesNotInventAddress(t *testing.T) {
	f := newCountryFixture(t, "SG")
	ctx := context.Background()
	if _, err := f.apply(ctx, "b", "c"); err != nil {
		t.Fatal(err)
	}
	h, err := f.runner.Store.Scores(ctx, time.Now().Add(-time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, e := range h.Events {
		if e.Kind != history.ScoreExit {
			continue
		}
		count++
		if e.IP != "" || e.Source != history.ScoreCandidate || e.Google == "" {
			t.Fatal("invalid evidence", e)
		}
	}
	if count != 2 {
		t.Fatal(h)
	}
}

func TestSurveyRestoresOnCancellationOrProductionChange(t *testing.T) {
	for _, reason := range []string{"cancel", "changed"} {
		t.Run(reason, func(t *testing.T) {
			f := newCountryFixture(t, "US")
			f.runner.Cfg.Speed.TraceURL = "https://example.invalid/trace"
			f.runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
				return probe.ExitResult{}, context.DeadlineExceeded
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.afterQuery = func(name string) {
				if name != "b" {
					return
				}
				if reason == "cancel" {
					cancel()
					return
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				g := f.proxies["direct"]
				g.Now = "c"
				f.proxies["direct"] = g
			}
			res, err := f.runner.Survey(ctx, f.group)
			if err == nil || res.Checked != 1 || res.WithoutIP != 1 || len(f.production()) != 0 || f.proxies["bench"].Now != "a" || len(f.queries) != 2 {
				t.Fatalf("result=%+v, err=%v, writes=%v, queries=%v", res, err, f.writes, f.queries)
			}
			ledger, err := f.runner.Store.ReadOnlySnapshot()
			if err != nil || ledger.PendingBytes != 0 || ledger.UsedBytes != 200 {
				t.Fatal(ledger, err)
			}
			h, err := f.runner.Store.Scores(context.Background(), time.Now().Add(-time.Minute), time.Now())
			if err != nil || len(h.Events) != 1 || h.Events[0].Node != "a" || h.Events[0].IP != "" {
				t.Fatalf("result retained for unverified route %+v, %v", h, err)
			}
		})
	}
}

func TestSurveyIncludesProbeOnlyButExcludesDialers(t *testing.T) {
	f := newCountryFixture(t, "US")
	f.runner.Cfg.Speed.TraceURL = "https://example.invalid/trace"
	f.group.Exclude = "^c$"
	f.runner.Cfg.Groups[0] = f.group
	f.runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
		return probe.ExitResult{}, context.DeadlineExceeded
	}
	b := f.proxies["b"]
	b.Dialer = "warp"
	f.proxies["b"] = b
	res, err := f.runner.Survey(context.Background(), f.group)
	if err != nil || res.Total != 2 || res.Checked != 2 || !slices.Equal(f.writes, []string{"bench=c", "bench=a"}) || !slices.Equal(f.queries, []string{"a", "c"}) {
		t.Fatal(res, err, f.writes, f.queries)
	}
}

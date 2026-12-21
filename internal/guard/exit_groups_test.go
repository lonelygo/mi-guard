//go:build cgo

package guard

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

func TestMapSurveyURLTestOnlyTouchesBench(t *testing.T) {
	for _, scenario := range []string{"normal", "drift", "budget", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			f := newCountryFixture(t, "US")
			ctx := context.Background()
			f.runner.Cfg.Speed.TraceURL = "https://example.invalid/trace"
			f.runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
				return probe.ExitResult{IP: "1.1.1.1", Country: "JP", Colo: "NRT"}, nil
			}
			f.proxies["Auto"] = model.Proxy{Name: "Auto", Type: "URLTest", Now: "a", All: []string{"a", "b", "c"}}
			f.proxies["mixed"] = model.Proxy{Name: "mixed", Type: "Selector", Now: "a", All: []string{"a", "Auto"}}
			for _, invalid := range []string{"Auto ", "mixed", "bench", "a", "GLOBAL"} {
				if _, err := f.runner.SurveyExitGroup(ctx, invalid); !errors.Is(err, ErrExitConfiguration) {
					t.Fatalf("surveyable %q: %v", invalid, err)
				}
			}
			if len(f.queries) > 0 || len(f.writes) > 0 {
				t.Fatal("invalid survey started")
			}
			switch scenario {
			case "drift":
				f.afterQuery = func(node string) {
					if node == "b" {
						f.mu.Lock()
						defer f.mu.Unlock()
						p := f.proxies["Auto"]
						p.Now = "c"
						f.proxies["Auto"] = p
					}
				}
			case "budget":
				f.runner.Cfg.Speed.MonthlyBytes = 1024
			case "timeout":
				f.runner.countryCheck = func(context.Context, string, time.Duration, probe.RouteCheck) (string, int64, error) {
					return "", 128, context.DeadlineExceeded
				}
			}
			result, err := f.runner.SurveyExitGroup(ctx, "Auto")
			if len(f.production()) != 0 || f.proxies["bench"].Now != "a" || len(f.runner.Cfg.Groups) != 1 || len(f.alerts) > 0 {
				t.Fatalf("side effects: %v, %v", f.writes, f.alerts)
			}
			if w, e := f.runner.Store.CountryWatches(); e != nil || len(w) > 0 {
				t.Fatal(w, e)
			}
			switch scenario {
			case "normal":
				if err != nil || result.Checked != 3 || !slices.Equal(f.queries, []string{"a", "b", "c"}) {
					t.Fatal(result, err, f.queries)
				}
				s, e := f.runner.Store.Scores(ctx, time.Now().Add(-time.Minute), time.Now())
				if e != nil || len(s.Events) != 3 || s.Events[0].Group != "Auto" || s.Events[0].CF != "JP" {
					t.Fatal(s, e)
				}
			case "drift":
				if !errors.Is(err, ErrExitChanged) || result.Checked != 1 || len(f.queries) != 2 {
					t.Fatal(result, err, f.queries)
				}
			case "budget":
				if !errors.Is(err, history.ErrBudget) || len(f.queries) > 0 || len(f.writes) > 0 {
					t.Fatal(result, err)
				}
			case "timeout":
				if err != nil || result.Checked != 3 || result.Unknown != 3 {
					t.Fatal(result, err)
				}
			}
		})
	}
}

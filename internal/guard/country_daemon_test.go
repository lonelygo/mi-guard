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

func (f *countryFixture) daemon(t *testing.T) *daemonRuntime {
	t.Helper()
	r := f.runner
	r.Cfg.Speed.QuickBytes = 256
	r.Cfg.Speed.ConfirmBytes = 1024
	r.Cfg.Speed.SweepBytes = 4096
	for _, sample := range []model.Sample{daemonSample(r, "b", "sweep", 100), daemonSample(r, "c", "sweep", 35)} {
		if err := r.Store.Record(context.Background(), sample); err != nil {
			t.Fatal(err)
		}
	}
	return &daemonRuntime{runner: r, groups: map[string]*groupRuntime{f.group.Name: {current: "a"}}, measureFn: func(context.Context, string, string, int64) (model.Sample, error) {
		t.Fatal("fresh history should not trigger a second download")
		return model.Sample{}, nil
	}}
}

func TestCountryWatcherRecoversDirectAndChecksNewPath(t *testing.T) {
	for _, country := range []string{"US", "SG"} {
		t.Run(country, func(t *testing.T) {
			f := newCountryFixture(t, country)
			d := f.daemon(t)
			ctx := context.Background()
			var w countryWatcher
			d.checkCurrentCountry(ctx, f.group, "a", false, &w)
			if w.failures != 1 || len(f.production()) != 0 || len(f.alerts) != 0 || time.Until(w.next) > time.Minute || time.Until(w.next) < 55*time.Second {
				t.Fatalf("first check %+v %v", w, f.alerts)
			}
			d.checkCurrentCountry(ctx, f.group, "a", false, &w)
			if len(f.queries) != 1 {
				t.Fatal("retry interval ignored")
			}
			w.next = time.Time{}
			d.checkCurrentCountry(ctx, f.group, "a", false, &w)
			if !slices.Equal(f.queries, []string{"a", "a", "b", "c"}) || !slices.Equal(f.production(), []string{"direct=c"}) ||
				len(f.alerts) != 1 || !strings.Contains(f.alerts[0], "地区异常恢复") || !d.currentIs("direct", "c") {
				t.Fatalf("after recovery %v, production %v, alerts %v", f.queries, f.production(), f.alerts)
			}
			if !slices.Contains(f.delayNames, "direct") {
				t.Fatal("selected group was not checked")
			}
			event, err := f.runner.Store.DecisionByID(ctx, f.events[0])
			if err != nil || event.Trigger != "countryRecovery" || event.CurrentGoogle.Country != "CN" || event.After != "c" {
				t.Fatalf("journal %+v %v", event, err)
			}
			d.checkCurrentCountry(ctx, f.group, "c", false, &w)
			if w.failures != 0 || w.node != "c" || time.Until(w.next) < 29*time.Minute {
				t.Fatalf("healthy schedule %+v", w)
			}
			watches, err := f.runner.Store.CountryWatches()
			if err != nil || watches[history.CountryWatchKey("direct", "")].Google.Country != country {
				t.Fatalf("watch %+v %v", watches, err)
			}
		})
	}
}

func TestCountryWatcherExhaustionRestartsAndRecovers(t *testing.T) {
	f := newCountryFixture(t, "SG")
	f.countries["c"] = "CN"
	d := f.daemon(t)
	ctx := context.Background()
	var w countryWatcher
	poll := func() {
		w.next = time.Time{}
		d.checkCurrentCountry(ctx, f.group, "a", false, &w)
	}
	poll()
	poll()
	if len(f.alerts) != 1 || !strings.HasPrefix(f.alerts[0], "region ") || len(f.production()) != 0 {
		t.Fatalf("exhaustion = %v, %v", f.alerts, f.writes)
	}
	if !strings.Contains(f.alerts[0], "3/3") || !strings.Contains(f.alerts[0], "CN × 2 · IR × 1") {
		t.Fatal("wrong pool tally or missing incumbent", f.alerts)
	}
	w = countryWatcher{}
	poll()
	poll()
	if len(f.alerts) != 1 {
		t.Fatalf("duplicate notification after scheduler restart %v", f.alerts)
	}
	f.countries["b"] = ""
	poll()
	if len(f.alerts) != 1 || len(f.production()) != 0 {
		t.Fatal("unknown result cleared the incident")
	}
	f.countries["c"] = "SG"
	poll()
	if !slices.Equal(f.production(), []string{"direct=c"}) || len(f.alerts) != 2 {
		t.Fatalf("recovery %v %v", f.production(), f.alerts)
	}
}

func TestProtectedHardRecoveryMeasuresBeforeCountryChecks(t *testing.T) {
	t.Run("funded", func(t *testing.T) { testProtectedHardRecovery(t, false) })
	t.Run("over-budget", func(t *testing.T) { testProtectedHardRecovery(t, true) })
}

func testProtectedHardRecovery(t *testing.T, allow bool) {
	f := newCountryFixture(t, "SG")
	d := f.daemon(t)
	if allow {
		f.runner.Cfg.Speed.MonthlyBytes = 1
		f.runner.Cfg.Speed.AllowOverBudget = true
	}
	// Cold start, with no reusable data. A failed download must never turn
	// into a heartbeat-only candidate, even if its Google country would match.
	f.runner.Store = history.New(t.TempDir()+"/cold.json", 50, 1)
	f.countries["b"] = "SG"
	var measured []string
	d.measureFn = func(_ context.Context, node, kind string, limit int64) (model.Sample, error) {
		if len(f.queries) != 0 || kind != "quick" || limit != f.runner.Cfg.Speed.QuickBytes {
			t.Fatal("wrong recovery sequence")
		}
		measured = append(measured, node)
		sample := daemonSample(f.runner, node, kind, 20)
		if node == "b" {
			sample.Mbps = 0
			sample.Error = "unavailable"
		}
		return sample, nil
	}
	err := d.recoverHard(context.Background(), f.group, "a")
	if err != nil || !slices.Equal(measured, []string{"b", "c"}) || !slices.Equal(f.queries, []string{"c"}) || !slices.Equal(f.production(), []string{"direct=c"}) {
		t.Fatalf("measurements %v probes %v writes %v err %v", measured, f.queries, f.writes, err)
	}
}

func TestCountryRecoveryBackoff(t *testing.T) {
	now := time.Now()
	for _, retry := range []time.Duration{time.Minute, 10 * time.Minute} {
		s := config.Schedule{GoogleRetry: retry, GoogleInterval: 30 * time.Minute}
		var w countryWatcher
		for i, minutes := range []int{1, 1, 5, 5, 15, 15} {
			w.schedule(s, "mismatch", now)
			wait := time.Duration(minutes) * time.Minute
			if retry > wait {
				wait = retry
			}
			if w.next.Sub(now) != wait {
				t.Fatalf("attempt %d interval %s", i, w.next.Sub(now))
			}
		}
		for _, recovered := range []string{"", "rate_limited", "budget"} {
			w.schedule(s, recovered, now)
			if w.next.Sub(now) != s.GoogleInterval {
				t.Fatal("fast retry on healthy, throttled or exhausted path")
			}
		}
	}
}

func TestCountryWatcherUnknownDoesNotSwitch(t *testing.T) {
	f := newCountryFixture(t, "US")
	f.countries["a"] = ""
	d := f.daemon(t)
	ctx := context.Background()
	var w countryWatcher
	for i := 0; i < 3; i++ {
		w.next = time.Time{}
		d.checkCurrentCountry(ctx, f.group, "a", false, &w)
	}
	if len(f.alerts) != 1 || !strings.Contains(f.alerts[0], "未确认") || len(f.production()) != 0 ||
		!slices.Equal(f.queries, []string{"a", "a", "a"}) {
		t.Fatalf("unknown = %v %v", f.queries, f.alerts)
	}
}

func TestFinalExitMismatchNeverRotatesHealthyFrontOrDirect(t *testing.T) {
	f := newCountryFixture(t, "SG")
	f.group = config.Group{Name: "warp", Mode: config.GroupModeChain, Chain: "chain", Direct: "direct", GoogleCountry: "SG"}
	f.runner.Cfg.Groups = append(f.runner.Cfg.Groups, f.group)
	f.countries["a"] = "SG"
	d := f.daemon(t)
	standby := &groupRuntime{current: "a", countryWake: make(chan struct{}, 1)}
	d.groups["direct"] = standby
	ctx := context.Background()
	var front, final countryWatcher
	d.checkCurrentCountry(ctx, f.group, "a", false, &front)
	for i := 0; i < 3; i++ {
		final.next = time.Time{}
		d.checkCurrentCountry(ctx, f.group, "a", true, &final)
	}
	watches, err := f.runner.Store.CountryWatches()
	if err != nil || watches[history.CountryWatchKey("warp", "chain")].Google.Country != "CN" ||
		watches[history.CountryWatchKey("warp", "")].Google.Country != "SG" || len(f.production()) != 0 ||
		len(f.alerts) != 1 || !strings.Contains(f.alerts[0], "最终出口") {
		t.Fatalf("%v %v %v", watches, f.alerts, err)
	}
	if len(standby.countryWake) != 1 || standby.lastCountryRequest.IsZero() {
		t.Fatal("final exit did not request a same-country standby check")
	}
}

func TestCountrySchedulerWakesAfterExternalFailedRanking(t *testing.T) {
	f := newCountryFixture(t, "US")
	d := f.daemon(t)
	d.groups[f.group.Name].countryWake = make(chan struct{}, 1)
	f.runner.Cfg.Schedule.GoogleRetry = 20 * time.Millisecond
	f.countries["a"] = "US"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	initial, done := make(chan struct{}), make(chan struct{})
	f.afterQuery = func(node string) {
		switch len(f.queries) {
		case 1:
			close(initial)
		case 6:
			close(done)
		}
	}
	// Replace the incumbent reading after its first lookup, without a
	// production write. A new CLI request should interrupt a 30-minute wait.
	lookup := f.runner.countryCheck
	f.runner.countryCheck = func(ctx context.Context, url string, timeout time.Duration, check probe.RouteCheck) (string, int64, error) {
		code, used, err := lookup(ctx, url, timeout, check)
		if len(f.queries) == 1 {
			f.countries["a"] = "CN"
		}
		return code, used, err
	}
	d.wg.Add(1)
	go d.countryLoop(ctx, f.group)
	defer func() { cancel(); d.wg.Wait() }()
	select {
	case <-initial:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := f.runner.Store.RequestCountryCheck(ctx, f.group.Name); err != nil {
		t.Fatal(err)
	}
	d.checkCountryRequest(f.group.Name)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("scheduler did not recover and re-check the selected path", ctx.Err())
	}
	cancel()
	d.wg.Wait()
	if !slices.Equal(f.queries, []string{"a", "a", "a", "b", "c", "c"}) || !slices.Equal(f.production(), []string{"direct=c"}) {
		t.Fatalf("checked %v, writes %v", f.queries, f.writes)
	}
}

func TestCountryWatcherRollbackAndHardRecovery(t *testing.T) {
	f := newCountryFixture(t, "US")
	d := f.daemon(t)
	ctx := context.Background()
	f.failing["direct"] = true
	if err := d.recoverHard(ctx, f.group, "a"); err == nil || !slices.Equal(f.production(), []string{"direct=c", "direct=a"}) || f.proxies["direct"].Now != "a" {
		t.Fatalf("unconfirmed recovery was kept or wrong node written: %v %v", err, f.writes)
	}
	f.failing["direct"] = false
	if err := d.recoverHard(ctx, f.group, "a"); err != nil || !d.currentIs("direct", "c") {
		t.Fatal(err, f.writes)
	}
}

func TestCountrySharedSweepOnlyBillsEachLeafOnce(t *testing.T) {
	f := newCountryFixture(t, "US")
	d := f.daemon(t)
	d.measureFn = func(_ context.Context, node, kind string, _ int64) (model.Sample, error) {
		sample := daemonSample(f.runner, node, kind, 20)
		sample.ProxyType = f.proxies[node].Type
		return sample, nil
	}
	round := map[string]model.Sample{}
	for i, nodes := range [][]string{{"a", "b"}, {"b", "a", "c"}} {
		evidence, billed, err := d.sweepGroup(context.Background(), f.group, nodes, round)
		if err != nil || len(evidence) != len(nodes) || len(billed) != 2-i {
			t.Fatalf("iteration %d: %v %v %v", i, evidence, billed, err)
		}
	}
	b := f.proxies["b"]
	b.Provider = "new"
	f.proxies["b"] = b
	_, billed, err := d.sweepGroup(context.Background(), f.group, []string{"b"}, round)
	if err != nil || len(billed) != 1 {
		t.Fatal("reused sample after provider changed")
	}
	for _, wantReuse := range []bool{false, true} {
		_, reused, err := d.roundMeasurement(context.Background(), f.group, "a", "quick", d.runner.Cfg.Speed.QuickBytes, round)
		if err != nil || reused != wantReuse {
			t.Fatalf("quick sample reuse = %v, want %v, err %v", reused, wantReuse, err)
		}
	}
}

func TestCountryWatchBudgetAndAbortedRecovery(t *testing.T) {
	f := newCountryFixture(t, "SG")
	d := f.daemon(t)
	ctx := context.Background()
	f.runner.Cfg.Speed.MonthlyBytes = 32
	var w countryWatcher
	d.checkCurrentCountry(ctx, f.group, "a", false, &w)
	if time.Until(w.next) < 29*time.Minute || len(f.queries) > 0 || len(f.production()) > 0 {
		t.Fatal("exhausted budget retried")
	}
	snap, err := f.runner.Store.Snapshot(ctx)
	if err != nil || snap.PendingBytes != 0 || snap.UsedBytes != 0 {
		t.Fatalf("%+v %v", snap, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := d.recoverCountry(ctx, f.group, "a", unknownCountry("timeout")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation %v", err)
	}
}

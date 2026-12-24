//go:build cgo

package guard

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/probe"
)

type idleStub struct {
	run    func(context.Context) probe.IdleResult
	closed bool
}

func (s *idleStub) Run(ctx context.Context) probe.IdleResult { return s.run(ctx) }
func (s *idleStub) Close() error                             { s.closed = true; return nil }

func TestIdleRestoresBeforeWaitingAndAccountsExcluded(t *testing.T) {
	f, srv := newControllerFixture(t)
	r := exitTestRunner(t, f, srv, true)
	r.Cfg.Groups = []config.Group{{Name: "direct", Mode: config.GroupModeSelector, Exclude: "^b$"}}
	r.Cfg.Speed.MonthlyBytes = IdleGrant - 1
	r.Cfg.LongConnection = config.LongConnection{Idle: 75 * time.Second, Timeout: time.Second, Targets: []string{"https://example.test"}}
	ctx := context.Background()
	if _, err := r.StabilitySweep(ctx, "direct", "b", 0); !errors.Is(err, history.ErrBudget) || len(f.writes) > 0 {
		t.Fatalf("quota %v %v", err, f.writes)
	}
	r.Cfg.Speed.MonthlyBytes = IdleGrant
	o := history.ExitObservation{Group: "direct", Node: "b", IP: "1.1.1.1", Country: "US", At: time.Now().Add(-time.Minute)}
	if err := r.Store.RecordExitFrom(ctx, o, history.ScoreSurvey); err != nil {
		t.Fatal(err)
	}
	checked := make(chan struct{})
	stream := &idleStub{run: func(ctx context.Context) probe.IdleResult {
		f.mu.Lock()
		if f.proxies["bench"].Now != "a" || f.proxies["direct"].Now != "a" {
			t.Error("not restored before idle")
		}
		f.mu.Unlock()
		lctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		if err := withSelectorLock(lctx, "measure", func() error { return nil }); err != nil {
			t.Error("measurement lock held during idle")
		}
		close(checked)
		return probe.IdleResult{Outcome: "closed", IdleElapsed: 50 * time.Second, Bytes: 3456}
	}}
	open := func(ctx context.Context, proxyURL, target string, opts probe.IdleOptions, check probe.RouteCheck) (idleStream, error) {
		if proxyURL != r.Cfg.Mihomo.TestProxy || target != "https://example.test" || opts.Idle != 75*time.Second || opts.MaxBytes != IdleGrant || check == nil {
			t.Errorf("unexpected opener %s %s %+v", proxyURL, target, opts)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.proxies["bench"].Now != "b" || f.proxies["direct"].Now != "a" {
			t.Error("not isolated")
		}
		return stream, nil
	}
	rows, err := r.stabilitySweep(ctx, "direct", "b", 0, open)
	if err != nil || len(rows) != 1 || rows[0].IdleMS != 50000 || rows[0].IP != "1.1.1.1" || rows[0].Outcome != "closed" || !slices.Equal(f.writes, []string{"bench=b", "bench=a"}) {
		t.Fatalf("events=%+v writes=%v err=%v", rows, f.writes, err)
	}
	<-checked
	snap, err := r.Store.ReadOnlySnapshot()
	if err != nil || snap.UsedBytes != 3456 || !stream.closed {
		t.Fatal(snap, stream.closed, err)
	}
	rows, err = r.Store.Stability(ctx, o.At, time.Now())
	if err != nil || len(rows) != 1 || rows[0].Kind != "idle" || rows[0].RoundID == "" ||
		rows[0].RoundAt == nil || rows[0].RoundSize != 1 || rows[0].TargetCount != 1 || rows[0].TraceCountry != "US" {
		t.Fatal(rows, err)
	}
}

func TestRecoveryRequiresMeasuredLossAndThreeSilentRounds(t *testing.T) {
	f, srv := newControllerFixture(t)
	r := exitTestRunner(t, f, srv, true)
	path := filepath.Join(t.TempDir(), "history.json")
	r.Store = history.New(path, 10, 1)
	g := config.Group{Name: "direct", Mode: config.GroupModeSelector, Exclude: "^b$"}
	r.Cfg.Groups = []config.Group{g}
	r.Cfg.Notifications = config.Notifications{Enabled: true, StabilityRecovery: true}
	r.Cfg.Speed.MonthlyBytes = 128 * IdleGrant
	r.Cfg.LongConnection = config.LongConnection{Idle: 75 * time.Second, Timeout: time.Second, Targets: []string{"https://a.test", "https://b.test"}}
	var sends int
	reject := true
	var retry func() error
	r.TryNotifyEvent = func(kind, title, body, link string, onFailure func() error) bool {
		if kind != "stability" || !strings.Contains(title, "b") || !strings.Contains(body, "6/6") ||
			!strings.Contains(body, "仅探测") || !strings.Contains(body, "50.0") || !strings.HasPrefix(link, "idle-") {
			t.Fatal(kind, title, body, link)
		}
		sends++
		retry = onFailure
		return !reject
	}
	run := func(node string, loss bool, ping time.Duration, want int) {
		t.Helper()
		open := func(_ context.Context, _, target string, _ probe.IdleOptions, _ probe.RouteCheck) (idleStream, error) {
			return &idleStub{run: func(context.Context) probe.IdleResult {
				if loss && target == "https://b.test" {
					return probe.IdleResult{Outcome: "closed", IdleElapsed: 50 * time.Second}
				}
				return probe.IdleResult{Outcome: "ok", IdleElapsed: 76 * time.Second}
			}}, nil
		}
		rows, err := r.stabilitySweep(context.Background(), "direct", node, ping, open)
		if err != nil || len(rows) != 2 || rows[0].RoundID != rows[1].RoundID || sends != want {
			t.Fatalf("rows=%+v err=%v sends=%d, want %d", rows, err, sends, want)
		}
	}
	run("a", true, 0, 0)
	for range 3 {
		run("a", false, 0, 0)
	} // not excluded
	for range 3 {
		run("b", false, 0, 0)
	} // never disconnected
	run("b", true, 0, 0)
	run("b", false, 20*time.Second, 0)
	for range 2 {
		run("b", false, 0, 0)
	}
	run("b", false, 0, 1) // queue rejected
	reject = false
	run("b", false, 0, 2)
	if err := retry(); err != nil {
		t.Fatal(err)
	} // asynchronous delivery failed
	run("b", false, 0, 3)
	r.Store = history.New(path, 10, 1)
	run("b", false, 0, 3)
	run("b", true, 0, 3)
	for range 2 {
		run("b", false, 0, 3)
	}
	run("b", false, 0, 4)
	for _, w := range f.writes {
		if !strings.HasPrefix(w, "bench=") {
			t.Fatal("production write", w)
		}
	}
}
func TestApplicationTrafficRequiresDirectManagedPath(t *testing.T) {
	r := Runner{Cfg: config.Config{Groups: []config.Group{{Name: "us", Mode: config.GroupModeSelector}}}}
	var snap mihomo.TrafficSnapshot
	for _, chain := range [][]string{{"rl", "us", "Google"}, {"warp", "rl", "us"}, {"other", "Google"}} {
		row := mihomo.TrafficConnection{Chains: chain, Start: time.Now()}
		row.Metadata.Process = "language_server"
		row.Metadata.Host = "daily-cloudcode-pa.googleapis.com"
		snap.Connections = append(snap.Connections, row)
	}
	routes := r.appRoutes(snap)
	if len(routes) != 3 || routes[0].Group != "us" || routes[0].Node != "rl" || routes[1].Group != "" || routes[2].Group != "" {
		t.Fatal(routes)
	}
}
func TestRecentTraceRequiresExactPathAndTime(t *testing.T) {
	now := time.Now().UTC()
	a := history.ExitObservation{At: now, Node: "n", Group: "g", IP: "1.1.1.1"}
	for _, modify := range []func(*history.ExitObservation){func(o *history.ExitObservation) { o.At = now.Add(-31 * time.Minute) }, func(o *history.ExitObservation) { o.Chain = "warp" }, func(o *history.ExitObservation) { o.Node = "q" }, func(o *history.ExitObservation) { o.Group = "p" }, func(o *history.ExitObservation) { o.At = now.Add(time.Second) }} {
		o := a
		modify(&o)
		e := history.StabilityEvent{At: now, Group: "g", Node: "n"}
		attachRecentIP(&e, []history.ExitObservation{o})
		if e.IP != "" {
			t.Fatal(e, o)
		}
	}
}

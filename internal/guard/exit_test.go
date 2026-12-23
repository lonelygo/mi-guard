//go:build cgo

package guard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

func TestTraceRetainsOnlyTheVerifiedDirectPeer(t *testing.T) {
	fixture, server := newControllerFixture(t)
	r := exitTestRunner(t, fixture, server, false)
	ctx := t.Context()
	const proxy = "http://127.0.0.1:17987"
	result := probe.ExitResult{EntryIP: "1.1.1.1:443", IP: "8.8.8.8", Country: "US"}
	r.exitCheck = checkedExit(fixture, proxy, []string{"a", "bench"}, result, nil)
	got, err := r.inspectExit(ctx, ExitTarget{Group: "direct", Current: "a"}, "a", proxy, nil, "bench", "a")
	if err != nil || got.EntryIP != "1.1.1.1" || got.IP != result.IP {
		t.Fatalf("paired trace: %+v %v", got, err)
	}
	if err := r.Store.RecordExit(ctx, got); err != nil {
		t.Fatal(err)
	}
	events, err := r.Store.Scores(ctx, got.At.Add(-time.Second), got.At.Add(time.Second))
	if err != nil || len(events.Events) != 1 || events.Events[0].EntryIP != got.EntryIP || events.Events[0].IP != got.IP {
		t.Fatalf("missing paired peer: %+v %v", events, err)
	}
	if got := exitObservation("warp", "chain", "a", result); got.EntryIP != "" {
		t.Fatalf("chain attributed to front: %+v", got)
	}
}

func TestMeasureUsesDownloadSocketsAndKeepsBudgetIndependent(t *testing.T) {
	fixture, server := newControllerFixture(t)
	r := testRunner(t, fixture, server)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodConnect {
			_, port, _ := net.SplitHostPort(req.RemoteAddr)
			local := req.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
			fixture.mu.Lock()
			peer := []string{"9.9.9.9:443", "1.1.1.1:443"}[len(fixture.connections)%2]
			fixture.connections = append(fixture.connections, map[string]any{
				"chains":   []string{"b", "bench"},
				"metadata": map[string]any{"network": "tcp", "sourcePort": port, "inboundPort": local.Port, "remoteDestination": peer},
			})
			fixture.mu.Unlock()
			// Serve the test body through this exact CONNECT socket. There
			// is no outbound connection and no request to a real server.
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
			_ = rw.Flush()
			get, err := http.ReadRequest(rw.Reader)
			if err != nil || get.Method != http.MethodGet {
				t.Errorf("expected a tunneled GET: %v", err)
				return
			}
			_ = get.Body.Close()
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1024\r\n\r\n")
			_, _ = rw.Write(make([]byte, 1024))
			_ = rw.Flush()
			return
		}
		t.Errorf("unexpected method %s", req.Method)
	}))
	defer proxy.Close()
	r.Cfg.Mihomo.TestProxy = proxy.URL
	r.Cfg.Speed.URL = "http://download.example/file"
	r.Cfg.Speed.BenchStreams = 2
	r.Cfg.Speed.MonthlyBytes = 1 << 20
	r.Cfg.Speed.Timeout = 5 * time.Second
	ctx := t.Context()
	s, err := r.Measure(ctx, "b", "bench", 2048)
	if err != nil || s.Error != "" || s.Mbps <= 0 || s.EntryIPs[0] != "1.1.1.1" || s.EntryIPs[1] != "9.9.9.9" {
		t.Fatalf("measurement %+v err=%v", s, err)
	}
	snap, err := r.Store.ReadOnlySnapshot()
	if err != nil || len(snap.Samples) != 1 || snap.UsedBytes != 2048 || snap.PendingBytes != 0 {
		t.Fatal(snap, err)
	}
	if err := r.Store.LoadDownloadEntries(ctx, snap.Samples); err != nil || snap.Samples[0].EntryIPs != s.EntryIPs {
		t.Fatal(snap.Samples, err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.connections) != 2 || len(fixture.delayNames) != 1 || fixture.proxies["bench"].Now != "a" || fixture.proxies["direct"].Now != "a" {
		t.Fatal("unexpected probe or selector change")
	}
}

func TestDownloadPeersPreserveEveryStreamOrNone(t *testing.T) {
	var peers downloadPeers
	done := make(chan struct{}, 3)
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "8.8.8.8"} {
		go func() { peers.add(ip); done <- struct{}{} }()
	}
	for range 3 {
		<-done
	}
	want := [model.MaxDownloadStreams]string{"1.1.1.1", "8.8.8.8", "8.8.8.8"}
	if peers.complete(3) != want || peers.complete(2)[0] != "" || peers.complete(4)[0] != "" {
		t.Fatalf("wrong per-stream proof: %v", peers.ips)
	}
	peers.add("")
	if peers.complete(4)[0] != "" {
		t.Fatal("accepted partial download proof")
	}
}

func TestExitTargetsExposeManagedCurrentAndOrdinaryDirectLeaves(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	runner.Cfg.Groups = []config.Group{{
		Name: "warp", Mode: config.GroupModeChain, Chain: "chain", GeoProxy: "http://127.0.0.1:17988",
	}}
	fixture.mu.Lock()
	fixture.proxies["policy"] = model.Proxy{Name: "policy", Type: "Selector", Now: "direct", All: []string{"direct", "a"}}
	fixture.proxies["dialer-front"] = model.Proxy{Name: "dialer-front", Type: "Selector", Now: "a", All: []string{"a", "b"}}
	fixture.proxies["dialed"] = model.Proxy{Name: "dialed", Type: "WireGuard", Dialer: "dialer-front"}
	fixture.proxies["GLOBAL"] = model.Proxy{Name: "GLOBAL", Type: "Selector", Now: "direct", All: []string{"direct"}}
	b := fixture.proxies["b"]
	b.Dialer = "warp"
	fixture.proxies["b"] = b
	fixture.mu.Unlock()

	targets, err := runner.ExitTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 {
		t.Fatalf("targets = %+v, want managed warp and ordinary direct", targets)
	}
	if got := targets[0]; got.Group != "warp" || got.Chain != "chain" || got.Current != "a" || !got.Managed || !slices.Equal(got.Nodes, []string{"a"}) {
		t.Fatalf("managed target = %+v", got)
	}
	if got := targets[1]; got.Group != "direct" || got.Chain != "" || got.Current != "a" || got.Managed || !slices.Equal(got.Nodes, []string{"a", "c"}) {
		t.Fatalf("ordinary target = %+v", got)
	}
}

func TestObserveManagedExitUsesPinnedChainWithoutSelectorWrites(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	runner.Cfg.Groups = []config.Group{{
		Name: "warp", Mode: config.GroupModeChain, Chain: "chain", GeoProxy: "http://127.0.0.1:17988",
	}}
	runner.exitCheck = checkedExit(fixture, "http://127.0.0.1:17988", []string{"chain"}, probe.ExitResult{
		IP: "2606:4700:4700::1111", Country: "US", Colo: "LAX", Warp: "on",
	}, nil)

	observation, err := runner.ObserveExit(context.Background(), "warp", "")
	if err != nil {
		t.Fatal(err)
	}
	if observation.Group != "warp" || observation.Chain != "chain" || observation.Node != "a" || observation.IP != "2606:4700:4700::1111" || observation.Warp != "on" {
		t.Fatalf("observation = %+v", observation)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	fixture.mu.Unlock()
	if len(writes) != 0 {
		t.Fatalf("managed observation wrote selectors: %v", writes)
	}
	snapshot, err := runner.Store.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if selected := snapshot.Selections["warp"]; selected.Node != "a" || !selected.LastSeen.Equal(observation.At) {
		t.Fatalf("managed selection tenure = %+v", selected)
	}
	assertLatestExit(t, runner, observation)
}

func TestManagedExitDiscoversExistingFixedChainListenerWithoutGeoProxy(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Mode: config.GroupModeChain, Chain: "chain"}}

	targets, err := runner.ExitTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 || targets[0].Group != "warp" || targets[0].Issue != "" {
		t.Fatalf("fixed-listener targets = %+v", targets)
	}
	runner.exitCheck = checkedExit(fixture, "http://127.0.0.1:17988", []string{"chain"}, probe.ExitResult{
		IP: "1.1.1.1", Country: "US", Colo: "IAD", Warp: "on",
	}, nil)
	observation, err := runner.ObserveExit(context.Background(), "warp", "")
	if err != nil {
		t.Fatal(err)
	}
	if observation.Group != "warp" || observation.Chain != "chain" || observation.Node != "a" || observation.IP != "1.1.1.1" {
		t.Fatalf("fixed-listener observation = %+v", observation)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.writes) != 0 {
		t.Fatalf("fixed-listener observation changed selectors: %v", fixture.writes)
	}
}

func TestManagedExitListsMissingFixedChainListenerAsConfigurationIssue(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Mode: config.GroupModeChain, Chain: "chain"}}
	core := "listeners:\n" +
		"  - name: bench\n    type: mixed\n    listen: 127.0.0.1\n    port: '17987'\n    proxy: bench\n" +
		"proxy-groups:\n  - name: bench\n    type: select\n    proxies: [a, b, c]\n" +
		"proxies:\n  - name: chain\n    dialer-proxy: warp\n"
	if err := os.WriteFile(runner.Cfg.Mihomo.ConfigPath, []byte(core), 0o600); err != nil {
		t.Fatal(err)
	}

	targets, err := runner.ExitTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 || targets[0].Group != "warp" || targets[0].Issue != "fixed-listener-required" {
		t.Fatalf("unavailable managed target = %+v", targets)
	}
	if _, err := runner.ObserveExit(context.Background(), "warp", ""); !errors.Is(err, ErrExitConfiguration) || !errors.Is(err, ErrExitListener) || !strings.Contains(err.Error(), "fixed loopback mixed/http listener") {
		t.Fatalf("missing fixed-listener error = %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.writes) != 0 {
		t.Fatalf("missing fixed-listener query changed selectors: %v", fixture.writes)
	}
}

func TestObserveOrdinaryCurrentBorrowsAndRestoresOnlyBench(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "c"
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()
	runner.exitCheck = checkedExit(fixture, runner.Cfg.Mihomo.TestProxy, []string{"bench", "a"}, probe.ExitResult{
		IP: "8.8.8.8", Country: "US", Colo: "SJC", Warp: "off",
	}, nil)

	observation, err := runner.ObserveExit(context.Background(), "direct", "")
	if err != nil {
		t.Fatal(err)
	}
	if observation.Group != "direct" || observation.Chain != "" || observation.Node != "a" || observation.IP != "8.8.8.8" {
		t.Fatalf("observation = %+v", observation)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	currentBench := fixture.proxies["bench"].Now
	currentDirect := fixture.proxies["direct"].Now
	fixture.mu.Unlock()
	if got := strings.Join(writes, ","); got != "bench=a,bench=c" {
		t.Fatalf("selector writes = %q, want isolated select and restore", got)
	}
	if currentBench != "c" || currentDirect != "a" {
		t.Fatalf("selectors after observation: bench=%q direct=%q", currentBench, currentDirect)
	}
	snapshot, err := runner.Store.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if selected := snapshot.Selections["direct"]; selected.Node != "a" || !selected.LastSeen.Equal(observation.At) {
		t.Fatalf("current selection tenure = %+v", selected)
	}
	assertLatestExit(t, runner, observation)
}

func TestObserveOrdinaryInactiveMemberDoesNotRewriteCurrentTenure(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	old := time.Now().Add(-time.Hour).UTC()
	if _, err := runner.Store.RecordSelection(context.Background(), "direct", "a", old, false); err != nil {
		t.Fatal(err)
	}
	runner.exitCheck = checkedExit(fixture, runner.Cfg.Mihomo.TestProxy, []string{"bench", "b"}, probe.ExitResult{
		IP: "1.1.1.1", Country: "US", Colo: "IAD", Warp: "off",
	}, nil)

	observation, err := runner.ObserveExit(context.Background(), "direct", "b")
	if err != nil {
		t.Fatal(err)
	}
	if observation.Node != "b" {
		t.Fatalf("observation = %+v", observation)
	}
	snapshot, err := runner.Store.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if selected := snapshot.Selections["direct"]; selected.Node != "a" || !selected.LastSeen.Equal(old) {
		t.Fatalf("inactive observation rewrote current tenure: %+v", selected)
	}
	assertLatestExit(t, runner, observation)
}

func TestObserveOrdinaryCurrentThroughStaticListenerAvoidsAllWrites(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, true)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.All = []string{"b", "c"}
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()
	targets, err := runner.ExitTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, target := range targets {
		if target.Group == "direct" {
			found = slices.Contains(target.Nodes, "a")
		}
	}
	if !found {
		t.Fatalf("static current member absent from catalog: %+v", targets)
	}
	runner.exitCheck = checkedExit(fixture, "http://127.0.0.1:17989", []string{"direct", "a"}, probe.ExitResult{
		IP: "9.9.9.9", Country: "US", Colo: "DFW", Warp: "off",
	}, nil)

	if _, err := runner.ObserveExit(context.Background(), "direct", "a"); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	fixture.mu.Unlock()
	if len(writes) != 0 {
		t.Fatalf("static listener observation wrote selectors: %v", writes)
	}
}

func TestCurrentExitRegionPairUsesSameRouteAndKeepsTraceOnUnknown(t *testing.T) {
	for _, tc := range []struct {
		name, group, proxy, google, reason string
		hops                               []string
		budget, bytes                      int64
	}{
		{"direct SG", "direct", "http://127.0.0.1:17987", "SG", "", []string{"bench", "a"}, 2 << 20, 83000},
		{"chained disagreement", "warp", "http://127.0.0.1:17988", "CN", "", []string{"chain"}, 2 << 20, 107000},
		{"Google timeout", "direct", "http://127.0.0.1:17987", "", "timeout", []string{"bench", "a"}, 2 << 20, 147},
		{"insufficient remaining budget", "direct", "http://127.0.0.1:17987", "", "budget", []string{"bench", "a"}, 128, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, server := newControllerFixture(t)
			runner := exitTestRunner(t, fixture, server, false)
			runner.Cfg.Groups = []config.Group{{Name: "warp", Mode: config.GroupModeChain, Chain: "chain"}}
			runner.Cfg.Speed.MonthlyBytes = tc.budget
			fixture.mu.Lock()
			bench := fixture.proxies["bench"]
			bench.Now = "c"
			fixture.proxies["bench"] = bench
			fixture.mu.Unlock()
			trace := probe.ExitResult{IP: "1.1.1.1", Country: "US"}
			runner.exitCheck = checkedExit(fixture, tc.proxy, tc.hops, trace, nil)
			calls := 0
			lookup := func(ctx context.Context, proxyURL string, timeout time.Duration, check probe.RouteCheck) (string, int64, error) {
				calls++
				if _, err := runner.exitCheck(ctx, proxyURL, runner.Cfg.Speed.TraceURL, timeout, check); err != nil {
					return "", 0, err
				}
				if tc.reason == "timeout" {
					return "", tc.bytes, context.DeadlineExceeded
				}
				return tc.google, tc.bytes, nil
			}
			observation, err := runner.observeExit(context.Background(), tc.group, "", lookup)
			if err != nil {
				t.Fatal(err)
			}
			g := observation.Google
			if observation.IP != trace.IP || observation.Country != trace.Country || g == nil ||
				g.At.Before(observation.At) || g.Country != tc.google || g.Reason != tc.reason ||
				(g.Status == history.GoogleRegionObserved) != (tc.reason == "") {
				t.Fatalf("trace=%+v Google=%+v", observation, g)
			}
			wantCalls := 1
			if tc.reason == "budget" {
				wantCalls = 0
			}
			snap, err := runner.Store.Snapshot(context.Background())
			if err != nil || calls != wantCalls || snap.UsedBytes != tc.bytes || snap.PendingBytes != 0 || len(snap.Samples) != 0 {
				t.Fatalf("probe calls=%d usage=%+v err=%v", calls, snap, err)
			}
			stored, err := runner.Store.LatestExits(context.Background())
			if err != nil || len(stored) != 1 || stored[0].Google == nil || *stored[0].Google != *g {
				t.Fatalf("stored result=%+v err=%v", stored, err)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.proxies["bench"].Now != "c" || fixture.proxies[tc.group].Now != "a" {
				t.Fatal("query changed a selector")
			}
			for _, write := range fixture.writes {
				if !strings.HasPrefix(write, "bench=") {
					t.Fatalf("query wrote production selector: %q", write)
				}
			}
		})
	}
}

func TestCurrentRegionQueryDiscardsChangedRouteAndAccountsBody(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, true)
	runner.Cfg.Speed.MonthlyBytes = 2 << 20
	runner.exitCheck = checkedExit(fixture, "http://127.0.0.1:17989", []string{"direct", "a"}, probe.ExitResult{IP: "8.8.8.8", Country: "US"}, nil)
	calls := 0
	lookup := func(context.Context, string, time.Duration, probe.RouteCheck) (string, int64, error) {
		calls++
		fixture.mu.Lock()
		group := fixture.proxies["direct"]
		group.Now = "b"
		fixture.proxies["direct"] = group
		fixture.mu.Unlock()
		return "US", 32000, nil
	}
	if _, err := runner.observeExit(context.Background(), "direct", "b", lookup); !errors.Is(err, ErrExitConfiguration) || calls != 0 {
		t.Fatal("accepted a specific node for a current-exit country check", err)
	}
	if _, err := runner.observeExit(context.Background(), "direct", "", lookup); !errors.Is(err, ErrExitChanged) || calls != 1 {
		t.Fatal("did not discard evidence after concurrent selection changed", err)
	}
	assertNoExits(t, runner)
	snap, err := runner.Store.Snapshot(context.Background())
	if err != nil || snap.UsedBytes != 32000 || snap.PendingBytes != 0 {
		t.Fatalf("discarded observation was not settled: %+v, %v", snap, err)
	}
}

func TestObserveExitRestoresBenchWhenSelectionAppliesButResponseFails(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "c"
	fixture.proxies["bench"] = bench
	fixture.failSelectResponse["bench"] = "a"
	fixture.mu.Unlock()

	if _, err := runner.ObserveExit(context.Background(), "direct", "a"); err == nil {
		t.Fatal("selection response failure unexpectedly succeeded")
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	benchNow := fixture.proxies["bench"].Now
	directNow := fixture.proxies["direct"].Now
	fixture.mu.Unlock()
	if strings.Join(writes, ",") != "bench=a,bench=c" || benchNow != "c" || directNow != "a" {
		t.Fatalf("lost-response cleanup: writes=%v bench=%q direct=%q", writes, benchNow, directNow)
	}
	assertNoExits(t, runner)
}

func TestObserveExitRefusesUnrestorableBenchBeforeMutation(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "missing"
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()

	if _, err := runner.ObserveExit(context.Background(), "direct", "a"); !errors.Is(err, ErrExitRestore) {
		t.Fatalf("unrestorable bench error = %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.writes) != 0 || fixture.proxies["direct"].Now != "a" {
		t.Fatalf("unrestorable bench changed selectors: writes=%v direct=%q", fixture.writes, fixture.proxies["direct"].Now)
	}
}

func TestObserveExitReportsPersistenceFailureAfterSafeCleanup(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "c"
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()
	runner.exitCheck = checkedExit(fixture, runner.Cfg.Mihomo.TestProxy, []string{"bench", "a"}, probe.ExitResult{IP: "203.0.113.1"}, nil)

	if _, err := runner.ObserveExit(context.Background(), "direct", "a"); !errors.Is(err, ErrExitPersistence) {
		t.Fatalf("persistence error = %v", err)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	benchNow := fixture.proxies["bench"].Now
	directNow := fixture.proxies["direct"].Now
	fixture.mu.Unlock()
	if strings.Join(writes, ",") != "bench=a,bench=c" || benchNow != "c" || directNow != "a" {
		t.Fatalf("persistence cleanup: writes=%v bench=%q direct=%q", writes, benchNow, directNow)
	}
	assertNoExits(t, runner)
}

func TestObserveExitReportsSafeConfigurationAndAddressClasses(t *testing.T) {
	t.Run("exact route identities", func(t *testing.T) {
		fixture, server := newControllerFixture(t)
		runner := exitTestRunner(t, fixture, server, false)
		if _, err := runner.ObserveExit(context.Background(), " direct ", ""); !errors.Is(err, ErrExitUnavailable) {
			t.Fatalf("whitespace-mutated group resolved unexpectedly: %v", err)
		}
		if _, err := runner.ObserveExit(context.Background(), "direct", " a "); !errors.Is(err, ErrExitUnavailable) {
			t.Fatalf("whitespace-mutated node resolved unexpectedly: %v", err)
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if len(fixture.writes) != 0 {
			t.Fatalf("invalid exact identities changed selectors: %v", fixture.writes)
		}
	})

	t.Run("missing trace", func(t *testing.T) {
		fixture, server := newControllerFixture(t)
		runner := exitTestRunner(t, fixture, server, false)
		runner.Cfg.Speed.TraceURL = ""
		if _, err := runner.ObserveExit(context.Background(), "direct", ""); !errors.Is(err, ErrExitConfiguration) || !errors.Is(err, ErrExitUnavailable) {
			t.Fatalf("missing trace error = %v", err)
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if len(fixture.writes) != 0 {
			t.Fatalf("missing trace changed selectors: %v", fixture.writes)
		}
	})

	t.Run("missing isolated listener", func(t *testing.T) {
		fixture, server := newControllerFixture(t)
		runner := exitTestRunner(t, fixture, server, false)
		if err := os.WriteFile(runner.Cfg.Mihomo.ConfigPath, []byte("proxy-groups:\n  - name: bench\n    type: select\n    proxies: [a]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := runner.ObserveExit(context.Background(), "direct", "a"); !errors.Is(err, ErrExitConfiguration) {
			t.Fatalf("missing listener error = %v", err)
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if len(fixture.writes) != 0 {
			t.Fatalf("missing listener changed selectors: %v", fixture.writes)
		}
	})

	t.Run("no public address", func(t *testing.T) {
		fixture, server := newControllerFixture(t)
		runner := exitTestRunner(t, fixture, server, false)
		fixture.mu.Lock()
		bench := fixture.proxies["bench"]
		bench.Now = "c"
		fixture.proxies["bench"] = bench
		fixture.mu.Unlock()
		runner.exitCheck = func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
			return probe.ExitResult{}, probe.ErrNoPublicExit
		}
		if _, err := runner.ObserveExit(context.Background(), "direct", "a"); !errors.Is(err, ErrExitNoPublicIP) || !errors.Is(err, ErrExitUnavailable) {
			t.Fatalf("no-public-IP error = %v", err)
		}
		fixture.mu.Lock()
		writes := append([]string(nil), fixture.writes...)
		benchNow := fixture.proxies["bench"].Now
		fixture.mu.Unlock()
		if strings.Join(writes, ",") != "bench=a,bench=c" || benchNow != "c" {
			t.Fatalf("no-public-IP cleanup: writes=%v bench=%q", writes, benchNow)
		}
		assertNoExits(t, runner)
	})
}

func TestObserveExitFailsClosedOnCurrentChangeAndRestoresBench(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "c"
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()
	runner.exitCheck = checkedExit(fixture, runner.Cfg.Mihomo.TestProxy, []string{"bench", "a"}, probe.ExitResult{IP: "8.8.4.4"}, func() {
		fixture.mu.Lock()
		direct := fixture.proxies["direct"]
		direct.Now = "b"
		fixture.proxies["direct"] = direct
		fixture.mu.Unlock()
	})

	if _, err := runner.ObserveExit(context.Background(), "direct", ""); !errors.Is(err, ErrExitChanged) {
		t.Fatalf("current-change error = %v", err)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	benchNow := fixture.proxies["bench"].Now
	fixture.mu.Unlock()
	if strings.Join(writes, ",") != "bench=a,bench=c" || benchNow != "c" {
		t.Fatalf("restore after current change: writes=%v bench=%q", writes, benchNow)
	}
	assertNoExits(t, runner)
}

func TestObserveExitRejectsARealTunnelOnTheWrongRoute(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "c"
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()
	runner.exitCheck = checkedExit(fixture, runner.Cfg.Mihomo.TestProxy, []string{"bench", "b"}, probe.ExitResult{IP: "8.8.8.8"}, nil)

	if _, err := runner.ObserveExit(context.Background(), "direct", "a"); !errors.Is(err, ErrExitUnavailable) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("wrong-route error = %v", err)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	benchNow := fixture.proxies["bench"].Now
	directNow := fixture.proxies["direct"].Now
	fixture.mu.Unlock()
	if strings.Join(writes, ",") != "bench=a,bench=c" || benchNow != "c" || directNow != "a" {
		t.Fatalf("wrong-route cleanup: writes=%v bench=%q direct=%q", writes, benchNow, directNow)
	}
	assertNoExits(t, runner)
}

func TestObserveExitPreservesExternallyChangedBenchAndReportsRestoreFailure(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	fixture.mu.Lock()
	bench := fixture.proxies["bench"]
	bench.Now = "c"
	fixture.proxies["bench"] = bench
	fixture.mu.Unlock()
	runner.exitCheck = checkedExit(fixture, runner.Cfg.Mihomo.TestProxy, []string{"bench", "a"}, probe.ExitResult{IP: "8.8.8.8"}, func() {
		fixture.mu.Lock()
		bench := fixture.proxies["bench"]
		bench.Now = "b"
		fixture.proxies["bench"] = bench
		fixture.mu.Unlock()
	})

	if _, err := runner.ObserveExit(context.Background(), "direct", "a"); !errors.Is(err, ErrExitRestore) {
		t.Fatalf("restore error = %v", err)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	benchNow := fixture.proxies["bench"].Now
	fixture.mu.Unlock()
	if strings.Join(writes, ",") != "bench=a" || benchNow != "b" {
		t.Fatalf("external bench choice was not preserved: writes=%v bench=%q", writes, benchNow)
	}
	assertNoExits(t, runner)
}

func TestDaemonStoresOnlyStableRouteProvenExitTelemetry(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, false)
	runner.Cfg.Schedule.GeoInterval = time.Minute
	var checkedRoute []string
	runner.geoCheck = func(_ context.Context, _ config.Group, expectedRoute []string) (probe.GeoResult, error) {
		checkedRoute = append([]string(nil), expectedRoute...)
		return probe.GeoResult{IP: "1.1.1.1", Loc: "US", Colo: "IAD", Warp: "on", OK: true}, nil
	}
	runtime := &daemonRuntime{runner: runner, groups: map[string]*groupRuntime{"warp": {current: "a"}}}
	group := config.Group{Name: "warp", Mode: config.GroupModeChain, Chain: "chain", GeoProxy: "http://127.0.0.1:17988"}
	runtime.maybeGeoCheck(context.Background(), group, "a")
	if !slices.Equal(checkedRoute, []string{"chain"}) {
		t.Fatalf("chain geo route proof = %v, want configured chain", checkedRoute)
	}
	exits, err := runner.Store.LatestExits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 1 || exits[0].Group != "warp" || exits[0].Chain != "chain" || exits[0].Node != "a" || exits[0].IP != "1.1.1.1" || exits[0].Warp != "on" {
		t.Fatalf("daemon exit observations = %+v", exits)
	}

	runtime.groups["warp"].lastGeo = time.Time{}
	runner.geoCheck = func(context.Context, config.Group, []string) (probe.GeoResult, error) {
		fixture.mu.Lock()
		warp := fixture.proxies["warp"]
		warp.Now = "b"
		fixture.proxies["warp"] = warp
		fixture.mu.Unlock()
		return probe.GeoResult{IP: "8.8.8.8", Loc: "US", Colo: "SJC", Warp: "on", OK: true}, nil
	}
	runtime.maybeGeoCheck(context.Background(), group, "a")
	exits, err = runner.Store.LatestExits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 1 || exits[0].IP != "1.1.1.1" {
		t.Fatalf("selection-changing daemon observation was stored: %+v", exits)
	}
}

func TestDaemonStoresSelectorGeoExitWithEmptyChain(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := exitTestRunner(t, fixture, server, true)
	runner.Cfg.Schedule.GeoInterval = time.Minute
	var checkedRoute []string
	runner.geoCheck = func(_ context.Context, _ config.Group, expectedRoute []string) (probe.GeoResult, error) {
		checkedRoute = append([]string(nil), expectedRoute...)
		return probe.GeoResult{IP: "9.9.9.9", Loc: "US", Colo: "DFW", Warp: "off", OK: true}, nil
	}
	runtime := &daemonRuntime{runner: runner, groups: map[string]*groupRuntime{"direct": {current: "a"}}}
	group := config.Group{Name: "direct", Mode: config.GroupModeSelector, GeoProxy: "http://127.0.0.1:17989"}

	runtime.maybeGeoCheck(context.Background(), group, "a")
	if !slices.Equal(checkedRoute, []string{"direct", "a"}) {
		t.Fatalf("selector geo route proof = %v, want group and physical member", checkedRoute)
	}
	exits, err := runner.Store.LatestExits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 1 || exits[0].Group != "direct" || exits[0].Chain != "" || exits[0].Node != "a" || exits[0].IP != "9.9.9.9" {
		t.Fatalf("selector exit observations = %+v", exits)
	}
}

func TestDaemonRejectsGeoExitWithUnprovenLiveRouteIdentity(t *testing.T) {
	tests := []struct {
		name          string
		group         config.Group
		fallbackRoute []string
		setup         func(*controllerFixture)
	}{
		{
			name:          "selector current is not a direct physical member",
			group:         config.Group{Name: "direct", Mode: config.GroupModeSelector, GeoProxy: "http://127.0.0.1:17989"},
			fallbackRoute: []string{"direct"},
			setup: func(fixture *controllerFixture) {
				direct := fixture.proxies["direct"]
				direct.Now = "nested"
				direct.All = append(direct.All, "nested")
				fixture.proxies["direct"] = direct
				fixture.proxies["nested"] = model.Proxy{Name: "nested", Type: "Selector", Now: "a", All: []string{"a"}}
			},
		},
		{
			name:          "selector physical member has its own dialer",
			group:         config.Group{Name: "direct", Mode: config.GroupModeSelector, GeoProxy: "http://127.0.0.1:17989"},
			fallbackRoute: []string{"direct"},
			setup: func(fixture *controllerFixture) {
				direct := fixture.proxies["direct"]
				direct.Now = "b"
				fixture.proxies["direct"] = direct
				member := fixture.proxies["b"]
				member.Dialer = "warp"
				fixture.proxies["b"] = member
			},
		},
		{
			name:          "chain does not use configured front as dialer",
			group:         config.Group{Name: "warp", Mode: config.GroupModeChain, Chain: "chain", GeoProxy: "http://127.0.0.1:17988"},
			fallbackRoute: []string{"chain"},
			setup: func(fixture *controllerFixture) {
				chain := fixture.proxies["chain"]
				chain.Dialer = "other"
				fixture.proxies["chain"] = chain
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture, server := newControllerFixture(t)
			runner := exitTestRunner(t, fixture, server, true)
			runner.Cfg.Schedule.GeoInterval = time.Minute
			fixture.mu.Lock()
			test.setup(fixture)
			current := fixture.proxies[test.group.Name].Now
			fixture.mu.Unlock()
			var checkedRoute []string
			runner.geoCheck = func(_ context.Context, _ config.Group, expectedRoute []string) (probe.GeoResult, error) {
				checkedRoute = append([]string(nil), expectedRoute...)
				return probe.GeoResult{IP: "1.1.1.1", Loc: "US", Colo: "IAD", Warp: "on", OK: true}, nil
			}
			runtime := &daemonRuntime{runner: runner, groups: map[string]*groupRuntime{test.group.Name: {current: current}}}

			runtime.maybeGeoCheck(context.Background(), test.group, current)
			if !slices.Equal(checkedRoute, test.fallbackRoute) {
				t.Fatalf("fallback Geo route = %v, want unchanged health route %v", checkedRoute, test.fallbackRoute)
			}
			exits, err := runner.Store.LatestExits(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(exits) != 0 {
				t.Fatalf("unproven route observation was stored: %+v", exits)
			}
		})
	}
}

func exitTestRunner(t *testing.T, fixture *controllerFixture, server *httptest.Server, staticDirect bool) *Runner {
	t.Helper()
	runner := testRunner(t, fixture, server)
	runner.Cfg.Mihomo.ConfigPath = filepath.Join(t.TempDir(), "config.yaml")
	runner.Cfg.Mihomo.TestProxy = "http://127.0.0.1:17987"
	runner.Cfg.Speed.TraceURL = "https://trace.example.test/cdn-cgi/trace"
	core := "listeners:\n" +
		"  - name: bench\n    type: mixed\n    listen: 127.0.0.1\n    port: '17987'\n    proxy: bench\n" +
		"  - name: geo\n    type: mixed\n    listen: 127.0.0.1\n    port: '17988'\n    proxy: chain\n"
	if staticDirect {
		core += "  - name: direct\n    type: http\n    listen: 127.0.0.1\n    port: '17989'\n    proxy: direct\n"
	}
	core += "proxy-groups:\n  - name: bench\n    type: select\n    proxies: [a, b, c]\n" +
		"proxies:\n  - name: chain\n    dialer-proxy: warp\n"
	if err := os.WriteFile(runner.Cfg.Mihomo.ConfigPath, []byte(core), 0o600); err != nil {
		t.Fatal(err)
	}
	return runner
}

func checkedExit(fixture *controllerFixture, wantProxy string, chains []string, result probe.ExitResult, afterCheck func()) func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error) {
	return func(ctx context.Context, proxyURL, traceURL string, _ time.Duration, check probe.RouteCheck) (probe.ExitResult, error) {
		if proxyURL != wantProxy {
			return probe.ExitResult{}, errors.New("unexpected proxy listener")
		}
		if traceURL != "https://trace.example.test/cdn-cgi/trace" {
			return probe.ExitResult{}, errors.New("unexpected trace target")
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return probe.ExitResult{}, err
		}
		defer listener.Close()
		accepted := make(chan net.Conn, 1)
		acceptErr := make(chan error, 1)
		go func() {
			connection, err := listener.Accept()
			if err != nil {
				acceptErr <- err
				return
			}
			accepted <- connection
		}()
		connection, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			return probe.ExitResult{}, err
		}
		defer connection.Close()
		var peer net.Conn
		select {
		case peer = <-accepted:
			defer peer.Close()
		case err := <-acceptErr:
			return probe.ExitResult{}, err
		case <-ctx.Done():
			return probe.ExitResult{}, ctx.Err()
		}
		local := connection.LocalAddr().(*net.TCPAddr)
		remote := connection.RemoteAddr().(*net.TCPAddr)
		fixture.mu.Lock()
		fixture.connections = []any{map[string]any{
			"chains":   chains,
			"metadata": map[string]any{"sourcePort": local.Port, "inboundPort": remote.Port, "network": "tcp", "remoteDestination": result.EntryIP},
		}}
		fixture.mu.Unlock()
		if err := check(ctx, connection); err != nil {
			return probe.ExitResult{}, err
		}
		if afterCheck != nil {
			afterCheck()
		}
		return result, nil
	}
}

func assertLatestExit(t *testing.T, runner *Runner, want history.ExitObservation) {
	t.Helper()
	exits, err := runner.Store.LatestExits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 1 || exits[0] != want {
		t.Fatalf("latest exits = %+v, want %+v", exits, want)
	}
}

func assertNoExits(t *testing.T, runner *Runner) {
	t.Helper()
	exits, err := runner.Store.LatestExits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(exits) != 0 {
		t.Fatalf("unexpected exit observations: %+v", exits)
	}
}

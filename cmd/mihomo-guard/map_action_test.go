package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

func TestMapActionPlanIsReadOnlyAndBindsExactChainAlias(t *testing.T) {
	fixture, server := newCommandController(t)
	fixture.proxies["chain"] = model.Proxy{Name: "chain", Type: "WireGuard", Dialer: "warp"}
	path := writeMapActionFixture(t, server.URL, "chain", 64<<20)
	historyPath := filepath.Join(filepath.Dir(path), "records", "history.json")

	var stdout bytes.Buffer
	if err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "plan", group: "chain"}); err != nil {
		t.Fatal(err)
	}
	var plan mapActionPlan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Schema != mapActionSchema || plan.Query != "chain" || plan.Group != "warp" || plan.Chain != "chain" ||
		plan.Type != "Selector" || plan.Current == nil || *plan.Current != "a" ||
		!slices.Equal(plan.Nodes, []string{"a", "b"}) || !slices.Equal(plan.SelectableNodes, []string{"a", "b"}) ||
		plan.BenchStreams != 4 || plan.BytesPerStream != 4<<20 || plan.GroupBytes != 32<<20 || plan.Token == "" {
		t.Fatalf("plan = %+v", plan)
	}
	fixture.mu.Lock()
	writes, delays := append([]string(nil), fixture.writes...), append([]string(nil), fixture.delays...)
	fixture.mu.Unlock()
	if len(writes) != 0 || len(delays) != 0 {
		t.Fatalf("plan caused controller mutations/probes: writes=%v delays=%v", writes, delays)
	}
	if _, err := os.Stat(historyPath); !os.IsNotExist(err) {
		t.Fatalf("plan created history ledger: %v", err)
	}
}

func TestMapActionRejectsFuzzyWhitespaceAndNonSelectorTargets(t *testing.T) {
	fixture, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 1024)
	for _, tc := range []struct {
		group string
		code  string
	}{
		{group: "war", code: "group-not-found"},
		{group: " warp", code: "group-not-found"},
	} {
		var stdout bytes.Buffer
		err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "plan", group: tc.group})
		if err == nil {
			t.Fatalf("%q unexpectedly succeeded", tc.group)
		}
		var plan mapActionPlan
		if decodeErr := json.Unmarshal(stdout.Bytes(), &plan); decodeErr != nil || plan.Error == nil || plan.Error.Code != tc.code {
			t.Fatalf("%q plan=%+v decode=%v err=%v", tc.group, plan, decodeErr, err)
		}
	}

	fixture.mu.Lock()
	proxy := fixture.proxies["warp"]
	proxy.Type = "URLTest"
	fixture.proxies["warp"] = proxy
	fixture.mu.Unlock()
	var stdout bytes.Buffer
	err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "plan", group: "warp"})
	var plan mapActionPlan
	if decodeErr := json.Unmarshal(stdout.Bytes(), &plan); err != nil || decodeErr != nil || plan.Type != "URLTest" ||
		len(plan.SelectableNodes) != 0 || !slices.Equal(plan.Nodes, []string{"a", "b"}) {
		t.Fatalf("non-selector plan=%+v decode=%v err=%v", plan, decodeErr, err)
	}
}

func TestMapActionPlansUnmanagedAutomaticGroupAndReportsExecutionPrepareErrorsAsResults(t *testing.T) {
	fixture, server := newCommandController(t)
	fixture.mu.Lock()
	fixture.proxies["automatic"] = model.Proxy{Name: "automatic", Type: "URLTest", Now: "a", All: []string{"a", "b"}}
	fixture.proxies[" spaced "] = model.Proxy{Name: " spaced ", Type: "Selector", Now: "a", All: []string{"a", "b"}}
	fixture.mu.Unlock()
	path := writeMapActionFixture(t, server.URL, "", 64<<20)
	corePath := filepath.Join(filepath.Dir(path), "core.yaml")
	core, err := os.ReadFile(corePath)
	if err != nil {
		t.Fatal(err)
	}
	core = append(core, []byte("  - {name: automatic, type: url-test, proxies: [a, b]}\n  - {name: ' spaced ', type: select, proxies: [a, b]}\n")...)
	if err := os.WriteFile(corePath, core, 0o600); err != nil {
		t.Fatal(err)
	}

	plan := readMapActionPlan(t, path, "automatic")
	if plan.Group != "automatic" || plan.Type != "URLTest" || !slices.Equal(plan.Nodes, []string{"a", "b"}) || len(plan.SelectableNodes) != 0 {
		t.Fatalf("automatic group plan = %+v", plan)
	}
	spaced := readMapActionPlan(t, path, " spaced ")
	if spaced.Query != " spaced " || spaced.Group != " spaced " || spaced.Type != "Selector" {
		t.Fatalf("exact whitespace group was normalized: %+v", spaced)
	}

	var stdout bytes.Buffer
	err = runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "quick", group: "missing", node: "a", token: "preview"})
	result := lastMapActionResult(t, stdout.Bytes())
	if err == nil || result.Event != "result" || result.Op != "quick" || result.Status != "failed" ||
		result.Error == nil || result.Error.Code != "group-not-found" {
		t.Fatalf("prepare failure result=%+v err=%v output=%s", result, err, stdout.String())
	}
}

func TestMapActionSelectsLiveOnlyPhysicalMemberWithoutBenchmarkMembership(t *testing.T) {
	fixture, server := newCommandController(t)
	fixture.mu.Lock()
	fixture.proxies["live-only"] = model.Proxy{Name: "live-only", Type: "Selector", Now: "c", All: []string{"c", "d"}}
	fixture.proxies["c"] = model.Proxy{Name: "c", Type: "Trojan", Provider: "private"}
	fixture.proxies["d"] = model.Proxy{Name: "d", Type: "Vless", Provider: "private"}
	fixture.mu.Unlock()
	path := writeMapActionFixture(t, server.URL, "", 64<<20)
	corePath := filepath.Join(filepath.Dir(path), "core.yaml")
	file, err := os.OpenFile(corePath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("  - {name: live-only, type: select, proxies: [c, d]}\n"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	plan := readMapActionPlan(t, path, "live-only")
	if len(plan.Nodes) != 0 || !slices.Equal(plan.SelectableNodes, []string{"c", "d"}) || plan.MeasurementNotice == "" || plan.SelectionNotice != "" {
		t.Fatalf("live-only plan = %+v", plan)
	}
	var measureOutput bytes.Buffer
	err = runMapAction(context.Background(), &measureOutput, path, mapActionOptions{op: "quick", group: "live-only", node: "d", token: plan.Token})
	measureResult := lastMapActionResult(t, measureOutput.Bytes())
	if err == nil || measureResult.Error == nil || measureResult.Error.Code != "measurement-unavailable" {
		t.Fatalf("live-only quick result=%+v err=%v", measureResult, err)
	}
	fixture.mu.Lock()
	if len(fixture.delays) != 0 || len(fixture.writes) != 0 {
		fixture.mu.Unlock()
		t.Fatalf("unavailable measurement had side effects: delays=%v writes=%v", fixture.delays, fixture.writes)
	}
	fixture.mu.Unlock()
	cfg, err := config.LoadGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	reservation, err := store.Reserve(context.Background(), cfg.Speed.MonthlyBytes, cfg.Speed.MonthlyBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(context.Background(), reservation, model.Sample{At: planTime(), Node: "quota-fill", Scope: "front", Kind: "bench",
		Bytes: cfg.Speed.MonthlyBytes, Profile: cfg.DownloadProfile(1, cfg.Speed.MonthlyBytes)}); err != nil {
		t.Fatal(err)
	}

	var selectOutput bytes.Buffer
	if err := runMapAction(context.Background(), &selectOutput, path, mapActionOptions{op: "select", group: "live-only", node: "d", token: plan.Token}); err != nil {
		t.Fatal(err)
	}
	selection := lastMapActionResult(t, selectOutput.Bytes())
	if selection.Status != "completed" || len(selection.Selections) != 1 || selection.Selections[0].Action != "switched" {
		t.Fatalf("live-only selection = %+v", selection)
	}
	fixture.mu.Lock()
	writes := append([]string(nil), fixture.writes...)
	fixture.mu.Unlock()
	if !slices.Equal(writes, []string{"live-only=d"}) {
		t.Fatalf("live-only selection writes = %v", writes)
	}
	decisions, err := store.RecentDecisions(context.Background(), 5)
	if errors.Is(err, history.ErrAnalyticsUnavailable) {
		t.Skip("SQLite decision journal unavailable without cgo")
	}
	if err != nil || len(decisions) == 0 || decisions[0].Group != "live-only" || decisions[0].Action != "switched" {
		t.Fatalf("live-only journal=%+v err=%v", decisions, err)
	}
}

func TestMapActionTokenSurvivesQuotaMovementAndUsesFreshRemainingBytes(t *testing.T) {
	_, server := newCommandController(t)
	monthly := int64((1 << 20) + 8)
	path := writeMapActionFixture(t, server.URL, "", monthly)
	plan := readMapActionPlan(t, path, "warp")
	cfg, err := config.LoadGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	reservation, err := store.Reserve(context.Background(), 16, monthly)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(context.Background(), reservation, model.Sample{At: planTime(), Node: "other", Scope: "front", Kind: "bench", Bytes: 16,
		Profile: cfg.DownloadProfile(1, 16)}); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	err = runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "quick", group: "warp", node: "a", token: plan.Token})
	result := lastMapActionResult(t, stdout.Bytes())
	if err == nil || result.Status != "failed" || result.Error == nil || result.Error.Code != "insufficient-quota" {
		t.Fatalf("fresh quota result=%+v err=%v", result, err)
	}
}

func TestMapActionRejectsInsufficientQuotaBeforeProbe(t *testing.T) {
	fixture, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 128)
	plan := readMapActionPlan(t, path, "warp")

	var stdout bytes.Buffer
	err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "quick", group: "warp", node: "a", token: plan.Token})
	result := lastMapActionResult(t, stdout.Bytes())
	if err == nil || result.Status != "failed" || result.Error == nil || result.Error.Code != "insufficient-quota" || len(result.Samples) != 0 {
		t.Fatalf("result=%+v err=%v output=%s", result, err, stdout.String())
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.delays) != 0 || len(fixture.writes) != 0 {
		t.Fatalf("quota rejection touched controller: delays=%v writes=%v", fixture.delays, fixture.writes)
	}
}

func TestMapActionOverBudgetKeepsActualBalance(t *testing.T) {
	_, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 128)
	previous := readMapActionPlan(t, path, "warp")
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	enabled := strings.Replace(string(contents), "speedtest:", "speedtest:\n  allow_over_budget: true", 1)
	if err := os.WriteFile(path, []byte(enabled), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	res, err := store.Reserve(ctx, 200, 200)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Discard(ctx, res, 200); err != nil {
		t.Fatal(err)
	}
	plan := readMapActionPlan(t, path, "warp")
	if !plan.AllowOverBudget || plan.RemainingBytes == nil || *plan.RemainingBytes != 0 || plan.Token == previous.Token {
		t.Fatalf("expected fresh policy with zero remaining: %+v", plan)
	}
	var stdout bytes.Buffer
	if err := runMapAction(ctx, &stdout, path, mapActionOptions{op: "quick", group: "warp", node: "a", token: plan.Token}); err == nil {
		t.Fatal("closed test listener unexpectedly produced a successful measurement")
	}
	result := lastMapActionResult(t, stdout.Bytes())
	if result.Error == nil || result.Error.Code != "measurement-failed" || len(result.Samples) != 1 {
		t.Fatalf("overage should reach the test listener: %+v", result)
	}
	stdout.Reset()
	if err := writeDashboardHistory(&stdout, path); err != nil {
		t.Fatal(err)
	}
	var dashboard DashboardSnapshot
	if err := json.Unmarshal(stdout.Bytes(), &dashboard); err != nil || !dashboard.AllowOverBudget ||
		dashboard.BudgetBytes != 128 || dashboard.UsedBytes != 200 || dashboard.PendingBytes != 0 {
		t.Fatalf("overage dashboard: %+v err=%v", dashboard, err)
	}
}

func TestMapActionRejectsStalePreviewWithoutProbeOrWrite(t *testing.T) {
	fixture, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 64<<20)
	plan := readMapActionPlan(t, path, "warp")
	fixture.mu.Lock()
	proxy := fixture.proxies["warp"]
	proxy.Now = "b"
	fixture.proxies["warp"] = proxy
	fixture.mu.Unlock()

	var stdout bytes.Buffer
	err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "select", group: "warp", node: "b", token: plan.Token})
	result := lastMapActionResult(t, stdout.Bytes())
	if err == nil || result.Status != "stale" || result.Error == nil || result.Error.Code != "stale-preview" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.delays) != 0 || len(fixture.writes) != 0 {
		t.Fatalf("stale rejection touched controller: delays=%v writes=%v", fixture.delays, fixture.writes)
	}
}

func TestMapActionQuickUsesOneStreamBenchProfileWithoutMutatingManualPlan(t *testing.T) {
	fixture, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 64<<20)
	plan := readMapActionPlan(t, path, "warp")
	prepared, prepareErr := prepareMapAction(context.Background(), path, "warp")
	if prepareErr != nil {
		t.Fatal(prepareErr)
	}
	quickRunner := mapActionMeasurementRunner(prepared.runner, "quick")
	if quickRunner == prepared.runner || quickRunner.Cfg.Speed.BenchStreams != 1 || prepared.runner.Cfg.Speed.BenchStreams != 4 {
		t.Fatalf("quick runner leaked profile mutation: quick=%d manual=%d", quickRunner.Cfg.Speed.BenchStreams, prepared.runner.Cfg.Speed.BenchStreams)
	}

	var stdout bytes.Buffer
	if err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "quick", group: "warp", node: "a", token: plan.Token}); err == nil {
		t.Fatal("closed test listener unexpectedly produced a successful quick measurement")
	}
	result := lastMapActionResult(t, stdout.Bytes())
	if result.Status != "failed" || result.Error == nil || result.Error.Code != "measurement-failed" || len(result.Samples) != 1 || result.Samples[0].Node != "a" {
		t.Fatalf("result=%+v output=%s", result, stdout.String())
	}
	cfg, err := config.LoadGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay).ReadOnlySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Samples) != 1 || snapshot.Samples[0].Kind != "bench" || snapshot.Samples[0].Profile.Streams != 1 ||
		snapshot.Samples[0].Profile.TotalBytes != cfg.Speed.QuickBytes {
		t.Fatalf("quick ledger sample = %+v", snapshot.Samples)
	}
	after := readMapActionPlan(t, path, "warp")
	if after.BenchStreams != 4 || after.BytesPerStream != 4<<20 || after.GroupBytes != 32<<20 {
		t.Fatalf("quick mutated manual profile: %+v", after)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.writes) != 0 {
		t.Fatalf("quick selector writes = %v", fixture.writes)
	}
}

func TestMapActionSelectEmitsStructuredSelectionAndNoSamples(t *testing.T) {
	_, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 64<<20)
	plan := readMapActionPlan(t, path, "warp")

	var stdout bytes.Buffer
	if err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "select", group: "warp", node: "b", token: plan.Token}); err != nil {
		t.Fatal(err)
	}
	result := lastMapActionResult(t, stdout.Bytes())
	if result.Status != "completed" || len(result.Samples) != 0 || len(result.Selections) != 1 ||
		result.Selections[0].Group != "warp" || result.Selections[0].Action != "switched" ||
		result.Selections[0].Before == nil || *result.Selections[0].Before != "a" ||
		result.Selections[0].After == nil || *result.Selections[0].After != "b" {
		t.Fatalf("selection result = %+v output=%s", result, stdout.String())
	}
}

func TestMapActionSelectReportsPartialAfterPrimarySwitchWhenFollowerUnavailable(t *testing.T) {
	_, server := newCommandController(t)
	path := writeMapActionFixture(t, server.URL, "", 64<<20)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("selection: {follow_groups: {warp: missing-follower}}\n"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	plan := readMapActionPlan(t, path, "warp")
	if plan.Follower == nil || plan.Follower.Group != "missing-follower" || plan.Follower.Current != nil || plan.Follower.Selectable {
		t.Fatalf("missing follower preview = %+v", plan.Follower)
	}

	var stdout bytes.Buffer
	err = runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "select", group: "warp", node: "b", token: plan.Token})
	result := lastMapActionResult(t, stdout.Bytes())
	if err == nil || result.Status != "partial" || len(result.Selections) < 2 || result.Selections[0].Action != "switched" ||
		result.Selections[1].Action != "skipped" || result.Error == nil {
		t.Fatalf("partial follower result=%+v err=%v output=%s", result, err, stdout.String())
	}
}

func writeMapActionFixture(t *testing.T, controller, chain string, monthlyBytes int64) string {
	t.Helper()
	dir := t.TempDir()
	corePath := filepath.Join(dir, "core.yaml")
	chainProxy := ""
	if chain != "" {
		chainProxy = fmt.Sprintf("\nproxies:\n  - {name: %s, type: wireguard, dialer-proxy: warp}\n", chain)
	}
	core := fmt.Sprintf(`listeners:
  - {name: guard-bench, type: http, listen: 127.0.0.1, port: "1", proxy: bench}
proxy-groups:
  - {name: warp, type: select, proxies: [a, b]}
  - {name: bench, type: select, proxies: [a, b]}
%s`, chainProxy)
	if err := os.WriteFile(corePath, []byte(core), 0o600); err != nil {
		t.Fatal(err)
	}
	mode := "mode: selector"
	if chain != "" {
		mode = fmt.Sprintf("mode: chain\n    chain: %s", chain)
	}
	path := filepath.Join(dir, "guard.yaml")
	guardYAML := fmt.Sprintf(`mihomo:
  controller: %q
  config_path: core.yaml
  test_group: bench
  test_proxy: http://127.0.0.1:1
speedtest:
  monthly_bytes: %d
history: {file: records/history.json, samples_per_node: 20}
notifications: {enabled: false}
groups:
  - name: warp
    %s
`, controller, monthlyBytes, mode)
	if err := os.WriteFile(path, []byte(guardYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readMapActionPlan(t *testing.T, path, group string) mapActionPlan {
	t.Helper()
	var stdout bytes.Buffer
	if err := runMapAction(context.Background(), &stdout, path, mapActionOptions{op: "plan", group: group}); err != nil {
		t.Fatal(err)
	}
	var plan mapActionPlan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func lastMapActionResult(t *testing.T, raw []byte) mapActionResult {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 {
		t.Fatal("empty map-action output")
	}
	var result mapActionResult
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &result); err != nil {
		t.Fatalf("decode final result: %v: %s", err, raw)
	}
	return result
}

func planTime() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

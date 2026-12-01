package guard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

func manualRequest(group, current, node string) ManualSelectionRequest {
	return ManualSelectionRequest{
		Group: group, ExpectedCurrent: current, Node: node,
		Follower: &ManualFollowerExpectation{Group: "direct", Current: "a", Type: "Selector"},
	}
}

func TestSelectNodeExactChainAliasAndFollowerWithoutBandwidthEvidence(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Chain: "chain", Direct: "direct"}}
	var notification string
	runner.NotifyEvent = func(_, _, body, _ string) { notification = body }

	results, err := runner.SelectNode(context.Background(), manualRequest("chain", "a", "b"))
	if err != nil || !slices.Equal(results, []SelectionResult{
		{Group: "warp", Before: "a", After: "b", Action: "switched", Reason: "用户手动选择指定节点"},
		{Group: "direct", Before: "a", After: "b", Action: "switched"},
	}) {
		t.Fatalf("SelectNode = %+v, %v", results, err)
	}
	if got := strings.Join(fixture.writes, ","); got != "warp=b,direct=b" {
		t.Fatalf("writes %q", got)
	}
	if !strings.Contains(notification, "手动选择") || strings.Contains(notification, "测速") || strings.Contains(notification, "Mbps") {
		t.Fatalf("dishonest manual notification %q", notification)
	}
	snapshot, err := runner.Store.Snapshot(context.Background())
	if err != nil || len(snapshot.Samples) != 0 || snapshot.UsedBytes != 0 || snapshot.PendingBytes != 0 {
		t.Fatalf("manual selection manufactured bandwidth evidence: %+v, %v", snapshot, err)
	}
}

func TestSelectNodeRejectsStalePrimaryWithoutWrite(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	request := manualRequest("warp", "stale", "b")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if !errors.Is(err, ErrManualOverride) || len(results) != 1 || results[0].Action != "error" || results[0].Before != "a" || results[0].After != "a" {
		t.Fatalf("stale SelectNode = %+v, %v", results, err)
	}
	if len(fixture.writes) != 0 {
		t.Fatalf("stale selection wrote %v", fixture.writes)
	}
}

func TestSelectNodeKeepsVerifiedCurrentWithoutWrite(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	request := manualRequest("warp", "a", "a")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if err != nil || len(results) != 1 || results[0].Action != "kept" || results[0].Before != "a" || results[0].After != "a" {
		t.Fatalf("kept SelectNode = %+v, %v", results, err)
	}
	if len(fixture.writes) != 0 || !slices.Equal(fixture.delayNames, []string{"warp"}) {
		t.Fatalf("kept writes=%v validations=%v", fixture.writes, fixture.delayNames)
	}
}

func TestSelectNodeNonSelectorIsFriendlyAndReadOnly(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	proxy := fixture.proxies["warp"]
	proxy.Type = "URLTest"
	fixture.proxies["warp"] = proxy
	request := manualRequest("warp", "a", "b")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if err != nil || len(results) != 1 || results[0].Action != "skipped" || !strings.Contains(results[0].Reason, "不支持手动切换") {
		t.Fatalf("non-selector SelectNode = %+v, %v", results, err)
	}
	if len(fixture.writes) != 0 {
		t.Fatalf("non-selector wrote %v", fixture.writes)
	}
}

func TestSelectNodeRollsBackFailedRoute(t *testing.T) {
	fixture, server := newControllerFixture(t)
	fixture.failOnSelection["warp"] = "b"
	runner := testRunner(t, fixture, server)
	request := manualRequest("warp", "a", "b")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if err == nil || len(results) != 1 || results[0].Action != "error" || results[0].After != "a" {
		t.Fatalf("failed-route SelectNode = %+v, %v", results, err)
	}
	if fixture.proxies["warp"].Now != "a" || !slices.Equal(fixture.writes, []string{"warp=b", "warp=a"}) {
		t.Fatalf("rollback state=%q writes=%v", fixture.proxies["warp"].Now, fixture.writes)
	}
}

func TestSelectNodeFollowerDriftIsIndependentPartialResult(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Chain: "chain", Direct: "direct"}}
	fixture.afterSelect = func(group, node string) {
		if group == "warp" && node == "b" {
			follower := fixture.proxies["direct"]
			follower.Now = "c"
			fixture.proxies["direct"] = follower
		}
	}
	results, err := runner.SelectNode(context.Background(), manualRequest("chain", "a", "b"))
	if !errors.Is(err, ErrManualOverride) || len(results) != 2 || results[0].Action != "switched" || results[1].Action != "skipped" {
		t.Fatalf("follower drift = %+v, %v", results, err)
	}
	if fixture.proxies["warp"].Now != "b" || fixture.proxies["direct"].Now != "c" || !slices.Equal(fixture.writes, []string{"warp=b"}) {
		t.Fatalf("partial state warp=%q direct=%q writes=%v", fixture.proxies["warp"].Now, fixture.proxies["direct"].Now, fixture.writes)
	}
}

func TestSelectNodeFollowerPreviewTypeDriftSkipsFollower(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Chain: "chain", Direct: "direct"}}
	follower := fixture.proxies["direct"]
	follower.Type = "URLTest"
	fixture.proxies["direct"] = follower
	results, err := runner.SelectNode(context.Background(), manualRequest("chain", "a", "b"))
	if !errors.Is(err, ErrManualOverride) || len(results) != 2 || results[0].Action != "switched" || results[1].Action != "skipped" {
		t.Fatalf("follower preview drift = %+v, %v", results, err)
	}
	if !slices.Equal(fixture.writes, []string{"warp=b"}) || fixture.proxies["direct"].Now != "a" {
		t.Fatalf("preview drift writes=%v direct=%q", fixture.writes, fixture.proxies["direct"].Now)
	}
}

func TestSelectNodePreservesExternalPrimaryOverride(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	fixture.afterSelect = func(group, node string) {
		if group == "warp" && node == "b" {
			primary := fixture.proxies["warp"]
			primary.Now = "c"
			fixture.proxies["warp"] = primary
		}
	}
	request := manualRequest("warp", "a", "b")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if !errors.Is(err, ErrManualOverride) || len(results) != 1 || results[0].Action != "error" || results[0].After != "c" {
		t.Fatalf("external override = %+v, %v", results, err)
	}
	if fixture.proxies["warp"].Now != "c" || !slices.Equal(fixture.writes, []string{"warp=b"}) {
		t.Fatalf("external override overwritten: state=%q writes=%v", fixture.proxies["warp"].Now, fixture.writes)
	}
}

func TestSelectNodeRejectsNonPhysicalDirectMember(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	fixture.proxies["nested"] = model.Proxy{Name: "nested", Type: "Selector", Now: "b", All: []string{"b"}}
	primary := fixture.proxies["warp"]
	primary.All = append(primary.All, "nested")
	fixture.proxies["warp"] = primary
	request := manualRequest("warp", "a", "nested")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if err == nil || len(results) != 1 || results[0].Action != "error" || len(fixture.writes) != 0 {
		t.Fatalf("non-physical SelectNode = %+v, %v, writes=%v", results, err, fixture.writes)
	}
}

func TestSelectNodeHonorsManagedExclusionWithoutWrite(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Mode: config.GroupModeSelector, Exclude: "^b$"}}
	request := manualRequest("warp", "a", "b")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if err == nil || len(results) != 1 || results[0].Action != "error" || len(fixture.writes) != 0 {
		t.Fatalf("excluded SelectNode = %+v, %v, writes=%v", results, err, fixture.writes)
	}
}

func TestSelectNodeReturnsConfirmedPrimaryWhenHistoryWriteFails(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	path := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(path+".selections.json", []byte("invalid JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.Store = history.New(path, 10, 1)
	request := manualRequest("warp", "a", "b")
	request.Follower = nil
	results, err := runner.SelectNode(context.Background(), request)
	if err == nil || len(results) != 1 || results[0].Action != "switched" || results[0].After != "b" || fixture.proxies["warp"].Now != "b" {
		t.Fatalf("history partial = %+v, %v, state=%q", results, err, fixture.proxies["warp"].Now)
	}
}

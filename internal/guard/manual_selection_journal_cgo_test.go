//go:build cgo

package guard

import (
	"context"
	"errors"
	"testing"

	"github.com/lonelygo/mi-guard/internal/config"
)

func TestSelectNodeJournalIsHonestManualDecision(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Chain: "chain", Direct: "direct", MinMbps: 99}}
	if _, err := runner.SelectNode(context.Background(), manualRequest("chain", "a", "b")); err != nil {
		t.Fatal(err)
	}
	decisions, err := runner.Store.RecentDecisions(context.Background(), 1)
	if err != nil || len(decisions) != 1 {
		t.Fatalf("decisions = %+v, %v", decisions, err)
	}
	event := decisions[0]
	if event.Source != "manual" || event.Trigger != "manualSelect" || event.Action != "switched" ||
		event.Before != "a" || event.After != "b" || event.Reason != "用户手动选择指定节点" ||
		len(event.Candidates) != 1 || event.ThresholdMbps != nil ||
		event.NearBestPct != 0 || event.MinMbps != 0 || len(event.Followers) != 1 || event.Followers[0].Action != "switched" {
		t.Fatalf("manual decision = %+v", event)
	}
	candidate := event.Candidates[0]
	if candidate.Node != "b" || candidate.Mbps != 0 || candidate.Rank != 0 || candidate.Validation != "passed" || !candidate.Selected {
		t.Fatalf("manual candidate = %+v", candidate)
	}
}

func TestSelectNodeStaleJournalRecordsUnrankedFailure(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	request := manualRequest("warp", "stale", "b")
	request.Follower = nil
	if _, err := runner.SelectNode(context.Background(), request); !errors.Is(err, ErrManualOverride) {
		t.Fatalf("stale error = %v", err)
	}
	decisions, err := runner.Store.RecentDecisions(context.Background(), 1)
	if err != nil || len(decisions) != 1 || decisions[0].Trigger != "manualSelect" || decisions[0].Action != "failed" ||
		len(decisions[0].Candidates) != 1 || decisions[0].Candidates[0].Rank != 0 || decisions[0].Candidates[0].Mbps != 0 {
		t.Fatalf("stale decision = %+v, %v", decisions, err)
	}
}

func TestSelectNodeKeptJournalHasVerifiedUnrankedCandidate(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	request := manualRequest("warp", "a", "a")
	request.Follower = nil
	if _, err := runner.SelectNode(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	decisions, err := runner.Store.RecentDecisions(context.Background(), 1)
	if err != nil || len(decisions) != 1 {
		t.Fatalf("decisions = %+v, %v", decisions, err)
	}
	event := decisions[0]
	if event.Trigger != "manualSelect" || event.Action != "kept" || event.Before != "a" || event.After != "a" ||
		event.Reason != "已选中指定节点" ||
		len(event.Candidates) != 1 || event.Candidates[0].Node != "a" || event.Candidates[0].Rank != 0 ||
		event.Candidates[0].Mbps != 0 || event.Candidates[0].Validation != "passed" || !event.Candidates[0].Selected {
		t.Fatalf("kept decision = %+v", event)
	}
}

func TestSelectNodeCancellationDuringFollowerKeepsVerifiedPrimaryJournal(t *testing.T) {
	fixture, server := newControllerFixture(t)
	runner := testRunner(t, fixture, server)
	runner.Cfg.Groups = []config.Group{{Name: "warp", Chain: "chain", Direct: "direct"}}
	ctx, cancel := context.WithCancel(context.Background())
	fixture.afterSelect = func(group, node string) {
		if group == "direct" && node == "b" {
			cancel()
		}
	}
	results, err := runner.SelectNode(ctx, manualRequest("chain", "a", "b"))
	if !errors.Is(err, context.Canceled) || len(results) != 2 || results[0].Action != "switched" || results[0].After != "b" {
		t.Fatalf("cancelled follower result = %+v, %v", results, err)
	}
	if fixture.proxies["warp"].Now != "b" || fixture.proxies["direct"].Now != "a" {
		t.Fatalf("cancelled follower state warp=%q direct=%q", fixture.proxies["warp"].Now, fixture.proxies["direct"].Now)
	}
	decisions, readErr := runner.Store.RecentDecisions(context.Background(), 1)
	if readErr != nil || len(decisions) != 1 || decisions[0].Trigger != "manualSelect" || decisions[0].Action != "switched" ||
		decisions[0].Before != "a" || decisions[0].After != "b" || len(decisions[0].Followers) != 1 || decisions[0].Followers[0].Action != "skipped" {
		t.Fatalf("cancelled follower decision = %+v, %v", decisions, readErr)
	}
}

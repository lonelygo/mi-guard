package guard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/model"
)

// ManualFollowerExpectation freezes the follower state shown in a map-action
// preview. The configured mapping remains authoritative; these fields only
// prevent a later action from mutating a follower whose state has drifted.
type ManualFollowerExpectation struct {
	Group   string
	Current string
	Type    string
}

// ManualSelectionRequest selects one exact, direct physical member. Group is
// either an exact live selector name or an exact configured chain alias.
type ManualSelectionRequest struct {
	Group           string
	ExpectedCurrent string
	Node            string
	Follower        *ManualFollowerExpectation
}

// SelectNode never downloads a speed sample. On protected groups it does
// account for the country response. A confirmed primary result is
// returned even when its independently guarded follower later reports drift.
func (r *Runner) SelectNode(ctx context.Context, request ManualSelectionRequest) (results []SelectionResult, resultErr error) {
	if request.Group == "" || request.ExpectedCurrent == "" || request.Node == "" {
		return nil, errors.New("manual selection needs exact group, current node and target node")
	}
	group := r.manualSelectionGroup(request.Group)
	if group.Name == r.Cfg.Mihomo.TestGroup || request.Node == r.Cfg.Mihomo.TestGroup {
		return nil, errors.New("the dedicated test selector cannot be a manual selection target")
	}
	event := newDecision(BenchTarget{
		Group: group, Current: request.ExpectedCurrent, DecisionTrigger: "manualSelect",
		Evidence: []model.Sample{{Node: request.Node}},
	}, nil, true, 0)
	event.NearBestPct, event.MinMbps = 0, 0
	recordCandidate := recordDecisionCandidate(&event)

	var notificationOld, notificationDetail string
	var notificationResult model.Sample
	resultErr = withSelectionLock(ctx, group, func() error {
		primary := SelectionResult{
			Group: group.Name, Before: request.ExpectedCurrent, After: request.ExpectedCurrent, Action: "error",
		}
		current, err := r.Core.Proxy(ctx, group.Name)
		if err != nil {
			primary.Reason = "无法读取当前手动选择组"
			results = append(results, primary)
			return fmt.Errorf("read %s: %w", model.QuoteName(group.Name), err)
		}
		primaryObserved := time.Now()
		primary.Before, primary.After = current.Now, current.Now
		if current.Type != "Selector" {
			primary.Action, primary.Reason = "skipped", nonSelectorReason(current.Type)
			results = append(results, primary)
			return nil
		}
		if current.Now != request.ExpectedCurrent {
			primary.Reason = "当前选择已变化，预览已经过期"
			results = append(results, primary)
			return fmt.Errorf("%w: %s is now %s, expected %s", ErrManualOverride, model.QuoteName(group.Name), model.QuoteName(current.Now), model.QuoteName(request.ExpectedCurrent))
		}
		if current.Now == "" || current.Now == r.Cfg.Mihomo.TestGroup || !contains(current.All, current.Now) {
			primary.Reason = "当前选择缺少可恢复的直接成员"
			results = append(results, primary)
			return errors.New("current selection is not a recoverable direct member")
		}
		if !contains(current.All, request.Node) {
			primary.Reason = "指定节点不是当前组的直接成员"
			results = append(results, primary)
			return fmt.Errorf("%s is not a direct member of %s", model.QuoteName(request.Node), model.QuoteName(group.Name))
		}

		follower := r.Cfg.Selection.Follower(group)
		var followerBefore model.Proxy
		var followerObserved time.Time
		var followerSnapshotErr error
		var snapshotFollower func() error
		if follower != "" && follower != group.Name && follower != r.Cfg.Mihomo.TestGroup {
			snapshotFollower = func() error {
				followerObserved = time.Now()
				if request.Follower == nil {
					followerSnapshotErr = fmt.Errorf("%w: preview did not include configured follower %s", ErrManualOverride, model.QuoteName(follower))
					return nil
				}
				followerBefore = model.Proxy{Name: request.Follower.Group, Type: request.Follower.Type, Now: request.Follower.Current}
				if request.Follower.Group != follower {
					followerSnapshotErr = fmt.Errorf("%w: configured follower is now %s, previewed %s", ErrManualOverride, model.QuoteName(follower), model.QuoteName(request.Follower.Group))
					return nil
				}
				observed, readErr := r.Core.Proxy(ctx, follower)
				if readErr != nil {
					followerSnapshotErr = readErr
					return nil
				}
				followerBefore = observed
				if observed.Now != request.Follower.Current || observed.Type != request.Follower.Type {
					followerSnapshotErr = fmt.Errorf("%w: follower %s is now %s (%s), expected %s (%s)", ErrManualOverride, model.QuoteName(follower), model.QuoteName(observed.Now), observed.Type, model.QuoteName(request.Follower.Current), request.Follower.Type)
				}
				return nil // Follower drift is independent of the primary write.
			}
		}

		chosen, detail, err := r.selectRanked(ctx, group, current, []model.Sample{{Node: request.Node}}, snapshotFollower, recordCandidate, &event)
		if err != nil {
			if observed, readErr := r.Core.Proxy(ctx, group.Name); readErr == nil {
				primary.After = observed.Now
			}
			primary.Reason = "指定节点未通过线路验证"
			if errors.Is(err, ErrCountryBlocked) {
				primary.Reason = detail
			}
			results = append(results, primary)
			return err
		}
		primary.After, primary.Action, primary.Reason = chosen.Node, "kept", "已选中指定节点"
		if chosen.Node != current.Now {
			primary.Action, primary.Reason = "switched", "用户手动选择指定节点"
		}
		results = append(results, primary)
		recordErr := r.recordSelection(ctx, primary, primaryObserved)
		if r.Store != nil {
			recordErr = errors.Join(recordErr, r.Store.SelectionOrigin(ctx, group.Name, chosen.Node, true))
		}
		if primary.Action == "kept" {
			return recordErr
		}

		if follower != "" {
			outcome, followErr := r.followSelection(ctx, follower, followerBefore, followerSnapshotErr, group, chosen)
			results = append(results, outcome)
			if outcome.Action == "skipped" && outcome.Reason == "跟随组已被其他操作修改，保留当前选择" && followErr == nil {
				followErr = fmt.Errorf("%w: follower %s changed after primary selection", ErrManualOverride, model.QuoteName(follower))
			}
			if group.Follow == "" {
				recordErr = errors.Join(recordErr, followErr)
			}
			recordErr = errors.Join(recordErr, r.recordSelection(ctx, outcome, followerObserved))
			switch outcome.Action {
			case "switched":
				detail = joinSelectionDetail(detail, followMessage(group, true))
			case "kept":
				detail = joinSelectionDetail(detail, followMessage(group, false))
			case "skipped":
				detail = joinSelectionDetail(detail, outcome.Reason)
			}
		} else if request.Follower != nil {
			outcome := SelectionResult{Group: request.Follower.Group, Before: request.Follower.Current,
				After: request.Follower.Current, Action: "skipped", Reason: "配置已不再要求该组跟随"}
			results = append(results, outcome)
			recordErr = errors.Join(recordErr, fmt.Errorf("%w: configured follower mapping changed", ErrManualOverride))
			detail = joinSelectionDetail(detail, outcome.Reason)
		}
		notificationOld, notificationResult, notificationDetail = current.Now, chosen, detail
		return recordErr
	})

	journalResults := append([]SelectionResult(nil), results...)
	if len(journalResults) > 0 && journalResults[0].Action == "error" {
		journalResults[0].Action = "failed"
	}
	if errors.Is(resultErr, ErrCountryBlocked) && len(journalResults) > 0 {
		journalResults[0].Action = "skipped"
		completeDecision(&event, journalResults, nil)
	} else {
		completeDecision(&event, journalResults, resultErr)
	}
	decisionErr := recordDecision(ctx, r.Store, event)
	eventID := ""
	if decisionErr == nil && r.Store != nil {
		eventID = event.ID
	} else if decisionErr != nil {
		r.logWarn("record manual selection decision failed", "group", group.Name, "action", event.Action, "error", decisionErr)
	}
	if notificationResult.Node != "" {
		r.notifySwitch(group, notificationOld, notificationResult, notificationDetail, eventID, "manualSelect")
	}
	if group.GoogleCountry != "" && resultErr == nil && (event.Action == "kept" || event.Action == "switched") {
		r.reportCountryDecision(ctx, group, event, eventID)
	}
	return results, resultErr
}

func (r *Runner) manualSelectionGroup(name string) config.Group {
	for _, group := range r.Cfg.Groups {
		if group.Name == name || group.Chain != "" && group.Chain == name {
			return group
		}
	}
	return config.Group{Name: name, Mode: config.GroupModeSelector}
}

func joinSelectionDetail(left, right string) string {
	if left == "" {
		return right
	}
	if right == "" {
		return left
	}
	return left + "；" + right
}

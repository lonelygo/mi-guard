package guard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/stability"
)

// Only a new, completed measurement can trigger an alert. Reading the
// scoreboard, editing an exclusion or restarting the app never emits one.
func (r *Runner) notifyStabilityRecovery(ctx context.Context, g config.Group, roundID string, rows []history.StabilityEvent) error {
	cfg := r.Cfg.Notifications
	if !cfg.Enabled || !cfg.StabilityRecovery || g.Exclude == "" ||
		(r.TryNotifyEvent == nil && r.NotifyEvent == nil && r.Notify == nil) {
		return nil
	}
	eligible := make(map[string]bool)
	for _, row := range rows {
		if row.Kind == history.StabilityIdle && row.Group == g.Name && row.RoundID == roundID && row.Outcome == "ok" && g.Excluded(row.Node) {
			eligible[row.Node] = true
		}
	}
	if len(eligible) == 0 {
		return nil
	}
	now := time.Now().UTC()
	events, err := r.Store.StabilityProbes(ctx, now.Add(-history.ScoreRetention), now)
	if err != nil {
		return err
	}
	analysis := stability.Analyze(g.Name, r.Cfg.LongConnection, events)
	var errs []error
	for node := range eligible {
		s := analysis.Nodes[node]
		if s == nil || s.State != "recovered" || s.LastRound != roundID {
			continue
		}
		claimed, err := r.Store.ClaimStabilityRecovery(ctx, s.RouteID, *s.LastLoss)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !claimed {
			continue
		}
		if r.Log != nil {
			r.Log.Info("idle probe recovered, review only", "group", g.Name, "node", node, "rounds", s.Streak, "previous_ms", s.LossMS)
		}
		checks := stability.RequiredRounds * len(r.Cfg.LongConnection.Targets)
		title := "长连接恢复待复核 · " + safeDecisionLabel(node)
		body := fmt.Sprintf("%s · 最近 %d 轮静默 %g 秒全部通过 (%d/%d)，上次在 %.1f 秒断开。\n仍为仅探测，未修改排除规则或切换节点。",
			safeDecisionLabel(g.Name), stability.RequiredRounds, r.Cfg.LongConnection.Idle.Seconds(), checks, checks, float64(s.LossMS)/1000)
		if r.TryNotifyEvent != nil {
			retry := func() error {
				retryCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				return r.Store.RetryStabilityRecovery(retryCtx, s.RouteID, *s.LastLoss)
			}
			if !r.TryNotifyEvent("stability", title, body, s.RouteID, retry) {
				errs = append(errs, retry())
			}
		} else if r.NotifyEvent != nil {
			r.NotifyEvent("stability", title, body, s.RouteID)
		} else {
			r.Notify("stability", title, body)
		}
	}
	return errors.Join(errs...)
}

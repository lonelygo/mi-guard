package guard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
)

// One consumer per ledger (the daemon lock). CLI and App measurements use
// the same transactional outbox, even if the helpers exit immediately.
func (d *daemonRuntime) exitEventLoop(ctx context.Context) {
	defer d.wg.Done()
	for ctx.Err() == nil {
		err := d.runner.dispatchExitChanges(ctx)
		if errors.Is(err, history.ErrAnalyticsUnavailable) {
			return
		}
		if err != nil && ctx.Err() == nil {
			d.runner.logWarn("read exit IP events failed", "error", err)
		}
		if !waitContext(ctx, 15*time.Second) {
			return
		}
	}
}

func (r *Runner) dispatchExitChanges(ctx context.Context) error {
	events, err := r.Store.DueExitChanges(ctx)
	if err != nil {
		return err
	}
	for _, e := range events {
		if len(e.Members) == 0 {
			continue
		}
		claimed, err := r.Store.ClaimExitChange(ctx, e.ID)
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		nodes := make([]string, 0, len(e.Members))
		for _, m := range e.Members {
			nodes = append(nodes, safeDecisionLabel(m.Current.Node))
		}
		slices.Sort(nodes)
		label := "节点直出"
		if e.Chain != "" {
			label = safeDecisionLabel(e.Chain) + " 最终出口"
		}
		if r.Log != nil {
			r.Log.Info("exit IP changed", "id", e.ID, "at", e.At, "path", label, "from", e.Before, "to", e.After, "nodes", nodes, "count", len(nodes))
		}
		if !r.Cfg.Notifications.Enabled || !r.Cfg.Notifications.ExitChange {
			continue
		}
		title := fmt.Sprintf("出口 IP 变更 · %d 个节点", len(nodes))
		body := fmt.Sprintf("%s · %s\n%s → %s", label, strings.Join(nodes[:min(4, len(nodes))], "、"), e.Before, e.After)
		if r.TryNotifyEvent != nil {
			retry := func() error {
				retryCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				return r.Store.RetryExitChange(retryCtx, e.ID)
			}
			if !r.TryNotifyEvent("exit", title, body, e.ID, retry) {
				if err := retry(); err != nil {
					return err
				}
			}
		} else if r.NotifyEvent != nil {
			r.NotifyEvent("exit", title, body, e.ID)
		} else if r.Notify != nil {
			r.Notify("exit", title, body)
		}
	}
	return nil
}

package guard

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

func (r *Runner) saveCountryWatch(ctx context.Context, group config.Group, node, chain string, google *history.GoogleRegionObservation, confirmedAt time.Time) {
	if google == nil || r.Store == nil {
		return
	}
	watch := history.CountryWatch{Node: node, Expected: group.GoogleCountry, Google: *google, ConfirmedAt: confirmedAt}
	if err := r.Store.RecordCountryWatch(ctx, group.Name, chain, watch); err != nil {
		r.logWarn("persist current country failed", "group", group.Name, "error", err)
	}
}

func (r *Runner) reportCountryDecision(ctx context.Context, group config.Group, event history.Decision, eventID string) {
	for _, item := range event.Candidates {
		if item.Validation == "passed" && item.Google != nil && item.Selected {
			r.saveCountryWatch(ctx, group, item.Node, "", item.Google, time.Now().UTC())
			r.countryAlert(ctx, group, "", "", item.Google.At, "", eventID, event.Action == "switched")
			return
		}
	}
	checked := strings.HasPrefix(event.Reason, "Google 地区校验未通过")
	if event.Action != "skipped" || !checked && event.Trigger != "countryRecovery" && event.Trigger != "hardFailure" {
		return
	}
	counts := countCountries(event)
	if r.Store != nil && event.Trigger != "countryRecovery" && (counts.wrong > 0 || counts.unknown > 0) {
		if err := r.Store.RequestCountryCheck(ctx, group.Name); err != nil {
			r.logWarn("request early country check failed", "group", group.Name, "error", err)
		}
	}
	level := "unknown"
	if checked && counts.wrong > 0 && counts.unknown == 0 && counts.other == 0 && counts.passed == 0 {
		level = "mismatch"
	}
	r.countryAlert(ctx, group, "", level, time.Now().UTC(), event.Reason, eventID, false)
}

// Only equal physical pools share an incident. A WARP final exit always
// has its own key, separate from the front/direct evidence.
func (r *Runner) countryAlertKey(ctx context.Context, group config.Group, chain string) string {
	name := group.Name
	if group.Chain != "" && chain == "" {
		direct := r.Cfg.Selection.LinkedSelector(group)
		if direct != "" && r.Cfg.Selection.GoogleCountry[direct] == group.GoogleCountry {
			all, err := r.Core.Proxies(ctx)
			if err == nil && len(all[name].All) > 0 {
				front, other := slices.Clone(all[name].All), slices.Clone(all[direct].All)
				slices.Sort(front)
				slices.Sort(other)
				if slices.Equal(front, other) {
					name = direct
				}
			}
		}
	}
	return strings.Join([]string{r.Cfg.Mihomo.Controller, group.GoogleCountry, name, chain}, "\x00")
}

func (r *Runner) countryAlert(ctx context.Context, group config.Group, chain, level string, at time.Time, body, eventID string, switched bool) {
	if !r.Cfg.Notifications.Enabled || !r.Cfg.Notifications.Region || r.Store == nil {
		return
	}
	key := r.countryAlertKey(ctx, group, chain)
	name := group.Name
	if chain != "" {
		name = chain + " 最终出口"
	} else if group.Chain != "" {
		name += " 前置"
	}
	err := r.Store.CountryTransition(ctx, key, level, at, func(recovered bool, retry func() error) bool {
		var title string
		switch {
		case recovered:
			if switched && r.Cfg.Notifications.Switch {
				return true // The verified switch already has its own linked receipt.
			}
			title = name + " 地区已恢复"
			body = fmt.Sprintf("Google 条款地区已确认 %s。", group.GoogleCountry)
		case level == "mismatch":
			title = name + " 地区不符"
		default:
			title = name + " 地区未确认"
		}
		if r.TryNotifyEvent != nil {
			return r.TryNotifyEvent("region", title, body, eventID, retry)
		}
		if r.NotifyEvent != nil {
			r.NotifyEvent("region", title, body, eventID)
			return true
		}
		if r.Notify != nil {
			r.Notify("region", title, body)
			return true
		}
		return false
	})
	if err != nil {
		r.logWarn("persist country alert failed", "group", group.Name, "error", err)
	}
}

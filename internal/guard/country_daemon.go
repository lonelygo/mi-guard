package guard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/policy"
	"github.com/lonelygo/mi-guard/internal/probe"
)

func (state *groupRuntime) wakeCountryCheck() {
	select {
	case state.countryWake <- struct{}{}:
	default:
	}
}

func (d *daemonRuntime) checkCountryRequest(group string) {
	requested, err := d.runner.Store.CountryCheckRequested(group)
	if err != nil {
		d.runner.logWarn("read country recheck request failed", "group", group, "error", err)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	state := d.groups[group]
	if requested.After(state.lastCountryRequest) {
		state.lastCountryRequest = requested
		state.wakeCountryCheck()
	}
}

// Each watcher belongs to a single goroutine. An observed selector change
// resets both paths. A failed WARP final check never contaminates its front.
type countryWatcher struct {
	node     string
	last     string
	failures int
	next     time.Time
	checked  time.Time
}

func (d *daemonRuntime) countryLoop(ctx context.Context, group config.Group) {
	defer d.wg.Done()
	var front, final countryWatcher
	wake := d.groups[group.Name].countryWake
	for ctx.Err() == nil {
		proxy, err := d.stableProxy(ctx, group.Name)
		delay := d.runner.Cfg.Schedule.GoogleRetry
		if err != nil || proxy.Now == "" {
			d.runner.logWarn("read selector for country check failed", "group", group.Name, "error", err)
			unavailable := history.JobStatus{Kind: "google", Group: group.Name, State: "route", Expected: group.GoogleCountry, Next: time.Now().Add(delay)}
			d.runner.recordJob(ctx, unavailable)
			if group.Chain != "" {
				unavailable.Chain = group.Chain
				d.runner.recordJob(ctx, unavailable)
			}
		} else {
			d.observe(group.Name, proxy.Now)
			d.mu.Lock()
			requested := d.groups[group.Name].lastCountryRequest
			d.mu.Unlock()
			if requested.After(front.checked) && front.failures == 0 {
				front.next = time.Time{}
			}
			d.checkCurrentCountry(ctx, group, proxy.Now, false, &front)
			next := front.next
			if group.Chain != "" && d.currentIs(group.Name, proxy.Now) {
				if requested.After(final.checked) && final.failures == 0 {
					final.next = time.Time{}
				}
				d.checkCurrentCountry(ctx, group, proxy.Now, true, &final)
				if final.next.Before(next) {
					next = final.next
				}
			}
			delay = time.Until(next)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (w *countryWatcher) schedule(schedule config.Schedule, state string, now time.Time) {
	if state != w.last {
		w.failures = 0
		w.last = state
	}
	delay := schedule.GoogleInterval
	if state != "" {
		w.failures++
		if state != "budget" && state != "rate_limited" {
			switch w.failures {
			case 1, 2:
				delay = schedule.GoogleRetry
			case 3, 4:
				delay = minDuration(5*time.Minute, delay)
			default:
				delay = minDuration(15*time.Minute, delay)
			}
			if delay < schedule.GoogleRetry {
				delay = schedule.GoogleRetry
			}
		}
	}
	w.next = now.Add(delay)
}

func (d *daemonRuntime) checkCurrentCountry(ctx context.Context, group config.Group, node string, final bool, w *countryWatcher) {
	if w.node != node {
		*w = countryWatcher{node: node}
	}
	if time.Now().Before(w.next) || ctx.Err() != nil {
		return
	}
	r := d.runner
	w.checked = time.Now()
	observation, err := r.observeCountry(ctx, group, node, node, final)
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, ErrExitChanged) || !d.currentIs(group.Name, node) {
		w.next = time.Now().Add(r.Cfg.Schedule.GoogleRetry)
		return
	}
	chain := ""
	if final {
		chain = group.Chain
	}
	if err != nil {
		r.logWarn("country observation unavailable", "group", group.Name, "chain", chain, "error", err)
		observation.Google = unknownCountry("route")
	}
	google := observation.Google
	if google == nil {
		google = unknownCountry("unknown")
	}
	defer func() {
		state := w.last
		if state == "" {
			state = "ok"
		}
		r.recordJob(ctx, history.JobStatus{Kind: "google", Group: group.Name, Chain: chain, Node: node, At: google.At, State: state, Country: google.Country, Expected: group.GoogleCountry, Next: w.next})
	}()
	if err != nil || observation.Group == "" {
		if e := r.Store.RecordRegionOnly(ctx, group.Name, chain, node, history.ScoreCurrent, *google); e != nil {
			r.logWarn("record unconfirmed country failed", "group", group.Name, "error", e)
		}
	}
	r.saveCountryWatch(ctx, group, node, chain, google, time.Time{})
	if google.Status == history.GoogleRegionObserved && google.Country == group.GoogleCountry {
		w.schedule(r.Cfg.Schedule, "", time.Now())
		r.countryAlert(ctx, group, chain, "", google.At, "", "", false)
		return
	}
	if google.Status != history.GoogleRegionObserved {
		reason := google.Reason
		if reason == "" {
			reason = "unknown"
		}
		w.schedule(r.Cfg.Schedule, reason, time.Now())
		r.logWarn("Google country unconfirmed", "group", group.Name, "chain", chain, "node", node, "reason", google.Reason)
		if w.failures >= 2 || google.Reason == "budget" {
			r.countryAlert(ctx, group, chain, "unknown", google.At, "当前线路的 Google 地区暂时无法确认，已保留原选择。", "", false)
		}
		return
	}
	w.schedule(r.Cfg.Schedule, "mismatch", time.Now())
	r.logWarn("Google country mismatch", "group", group.Name, "chain", chain, "node", node, "expected", group.GoogleCountry, "observed", google.Country)
	if w.failures < 2 {
		return
	}
	if final {
		// Keep the separately managed direct group ready as an alternative.
		// Nothing here changes an application rule or rotates the live tunnel.
		if w.failures == 2 {
			direct := r.Cfg.Selection.LinkedSelector(group)
			d.mu.Lock()
			if standby := d.groups[direct]; standby != nil && direct != group.Name && r.Cfg.Selection.GoogleCountry[direct] == group.GoogleCountry {
				standby.lastCountryRequest = time.Now()
				standby.wakeCountryCheck()
			}
			d.mu.Unlock()
		}
		r.countryAlert(ctx, group, chain, "mismatch", google.At,
			fmt.Sprintf("当前前置 %s，整条链的 Google 条款地区为 %s，预期 %s。", safeDecisionLabel(node), google.Country, group.GoogleCountry), "", false)
		return
	}
	if reason, err := d.runner.automaticBlock(group.Name, node, "countryRecovery"); err != nil || reason != "" {
		if w.failures == 2 {
			r.countryAlert(ctx, group, "", "mismatch", google.At, "地区不符，自动切换受保护或保护状态不可用，保留当前线路。", "", false)
		}
		return
	}
	if d.inCooldown(group.Name) {
		return
	}
	started := time.Now()
	if err := d.recoverCountry(ctx, group, node, google); err != nil && ctx.Err() == nil {
		r.logWarn("country recovery incomplete", "group", group.Name, "error", err)
		if !errors.Is(err, ErrManualOverride) && !errors.Is(err, ErrExitChanged) {
			r.countryAlert(ctx, group, "", "unknown", google.At, "当前节点地区不符，未能确认替代线路，将自动复查。", "", false)
		}
	}
	// A long set of downloads must not turn a retry into an immediate loop.
	w.next = w.next.Add(time.Since(started))
	if until := time.Unix(0, r.countryResume.Load()); until.After(w.next) {
		w.next = until
	}
}

// Reuse recent comparable throughput, filling gaps with a quick measurement.
// Retrying country evidence alone must not trigger another full download.
func (d *daemonRuntime) recoverCountry(ctx context.Context, group config.Group, current string, google *history.GoogleRegionObservation) error {
	r := d.runner
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	state := d.groups[group.Name]
	if state.recovering || google == nil && time.Now().Before(state.retryRecovery) || time.Now().UnixNano() < r.countryResume.Load() {
		d.mu.Unlock()
		return nil
	}
	state.recovering = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		state.recovering = false
		d.mu.Unlock()
	}()
	nodes, err := d.candidates(ctx, group.Name)
	if err != nil {
		r.countryAlert(ctx, group, "", "unknown", time.Now(), "当前线路异常，无法读取完整候选列表，已保留原选择。", "", false)
		return err
	}
	past, err := r.Store.Snapshot(ctx)
	if err != nil {
		return err
	}
	trigger, tolerance := "countryRecovery", r.Cfg.Selection.NearBestPct
	var gate policy.LatencyGate
	if google == nil {
		// Hard outages keep the existing reliability-first order but can
		// no longer fall back to a heartbeat-only, unmeasured candidate.
		trigger, tolerance = "hardFailure", 100
	} else {
		gate, err = r.GroupLatencyGate(group.Name)
		if err != nil {
			return err
		}
	}
	known, missing := d.candidateHistory(ctx, nodes, past.Samples, time.Now().Add(-r.Cfg.Selection.MaxAge))
	evidence := withoutNode(known, current)
	remaining := max(0, r.Cfg.Speed.ReservationLimit()-past.UsedBytes)
	for _, m := range missing {
		if m.Node == current {
			continue
		}
		if !d.currentIs(group.Name, current) {
			return ErrManualOverride
		}
		if remaining-probe.GoogleCountryReadLimit < r.Cfg.Speed.QuickBytes {
			break // Keep enough budget to validate a measured candidate.
		}
		sample, err := d.measure(ctx, m.Node, "quick", r.Cfg.Speed.QuickBytes)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.logWarn("country recovery measurement unavailable", "group", group.Name, "node", m.Node, "error", err)
			if errors.Is(err, history.ErrBudget) {
				break
			}
			return err
		}
		evidence = append(evidence, sample)
		remaining -= sample.Bytes
	}
	if !d.currentIs(group.Name, current) {
		return ErrManualOverride
	}
	ranked := policy.Rank(current, gate.Filter(evidence), past.Samples, tolerance)
	target := BenchTarget{Group: group, Current: current, Evidence: evidence, History: past.Samples, DecisionTrigger: trigger, CurrentGoogle: google, LatencyGate: gate}
	results, err := r.applySelections(ctx, target, ranked, false)
	if len(results) > 0 && results[0].Action == "switched" {
		d.markSwitched(group.Name, results[0].After)
	} else if err == nil {
		d.mu.Lock()
		if state.current == current {
			state.retryRecovery = time.Now().Add(r.Cfg.Schedule.GoogleRetry)
		}
		d.mu.Unlock()
	}
	return err
}

// Each round is owned by a single scheduler. Reuse only the same physical
// path and measurement kind, never a Google permit or a production choice.
func (d *daemonRuntime) roundMeasurement(ctx context.Context, group config.Group, node, kind string, limit int64, round map[string]model.Sample) (model.Sample, bool, error) {
	if group.GoogleCountry == "" || round == nil {
		sample, err := d.measure(ctx, node, kind, limit)
		return sample, false, err
	}
	if old, ok := round[node]; ok && old.Kind == kind {
		member, err := d.runner.Core.Proxy(ctx, node)
		if err == nil && physical(member) && member.Dialer == "" && member.Provider == old.Provider && member.Type == old.ProxyType {
			return old, true, nil
		}
	}
	sample, err := d.measure(ctx, node, kind, limit)
	if err == nil && sample.Scope == "front" && sample.Node == node {
		round[node] = sample
	}
	return sample, false, err
}

// Return the group's complete evidence separately from downloads billed in this pass.
func (d *daemonRuntime) sweepGroup(ctx context.Context, group config.Group, nodes []string, round map[string]model.Sample) (fresh, downloads []model.Sample, err error) {
	if group.GoogleCountry == "" {
		fresh, err = d.runner.Scan(ctx, nodes, "sweep", d.runner.Cfg.Speed.SweepBytes)
		return fresh, fresh, err
	}
	for _, node := range nodes {
		sample, reused, measureErr := d.roundMeasurement(ctx, group, node, "sweep", d.runner.Cfg.Speed.SweepBytes, round)
		if sample.Node != "" {
			fresh = append(fresh, sample)
			if !reused {
				downloads = append(downloads, sample)
			}
		}
		if measureErr != nil {
			return fresh, downloads, measureErr
		}
	}
	return fresh, downloads, nil
}

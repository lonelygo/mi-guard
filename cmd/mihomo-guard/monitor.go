package main

import (
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/probe"
)

// Expose current schedules without logging into the controller or running
// any probe. Report the last real result and today's reservation separately.
type monitorSnapshot struct {
	Running   *bool        `json:"running,omitempty"`
	ReadError bool         `json:"readError,omitempty"`
	Jobs      []monitorJob `json:"jobs"`
}
type monitorJob struct {
	history.JobStatus
	Required  int64 `json:"required,omitempty"`
	Shortfall int64 `json:"shortfall,omitempty"`
	Overdue   bool  `json:"overdue,omitempty"`
}

func dashboardMonitor(cfg config.Config, store *history.Store, past history.Snapshot, now time.Time, groups []LedgerGroup) *monitorSnapshot {
	if len(cfg.Groups) == 0 {
		return nil
	}
	result := &monitorSnapshot{}
	running, err := store.DaemonRunning()
	if err == nil {
		result.Running = &running
	} else {
		result.ReadError = true
	}
	jobs, err := store.JobStatuses()
	if err != nil {
		result.ReadError = true
	}
	started := jobs[history.JobStatus{Kind: "start", Group: "*"}.Key()].At
	pulses := map[string]history.HeartbeatAggregate{}
	for _, v := range past.Heartbeats {
		pulses[v.Scope] = v
	}
	add := func(j history.JobStatus, need int64, grace time.Duration) {
		j.Group, j.Chain, j.Node = dashboardLabel(j.Group), dashboardLabel(j.Chain), dashboardLabel(j.Node)
		line := monitorJob{JobStatus: j, Required: need}
		remaining := max(int64(0), cfg.Speed.ReservationLimit()-past.UsedBytes)
		if need > remaining {
			line.Shortfall = need - remaining
		}
		line.Overdue = running && !j.Next.IsZero() && now.After(j.Next.Add(grace))
		if !running {
			line.Next = time.Time{}
		}
		result.Jobs = append(result.Jobs, line)
	}
	for i, g := range cfg.Groups {
		beat := history.JobStatus{Kind: "heartbeat", Group: g.Name, State: "waiting"}
		if old, ok := jobs[beat.Key()]; ok {
			beat = old
		}
		if p, ok := pulses[g.ProbeTarget()]; ok && p.LastAt.After(beat.At) {
			beat.State = "ok"
			beat.At = p.LastAt
			beat.Next = beat.At.Add(cfg.Schedule.HeartbeatInterval)
			if p.LastError != "" {
				beat.State = "failed"
			} else {
				beat.LastValid = p.LastAt
			}
		}
		add(beat, 0, cfg.Schedule.HeartbeatInterval+2*cfg.Schedule.HeartbeatTimeout)
		job := func(kind, chain string) history.JobStatus {
			j := history.JobStatus{Kind: kind, Group: g.Name, Chain: chain, State: "waiting"}
			if old, ok := jobs[j.Key()]; ok {
				j = old
			}
			if j.At.Before(started) || !running {
				j.Next = time.Time{}
				if j.State == "running" {
					j.State = "interrupted"
				}
			}
			return j
		}
		if g.GoogleCountry != "" {
			country := func(chain string, w *history.GoogleRegionObservation) {
				j := job("google", chain)
				// Ignore the previous node's check after a selection change.
				// The validated current watch also works on a pre-1.0 ledger.
				tenure := past.Selections[g.Name]
				if (j.Expected != "" && j.Expected != g.GoogleCountry) ||
					(j.Node != "" && tenure.Node != "" && (j.Node != tenure.Node || j.At.Before(tenure.Since))) {
					j = history.JobStatus{Kind: "google", Group: g.Name, Chain: chain, State: "waiting"}
				}
				j.Expected = g.GoogleCountry
				if w != nil && w.At.After(j.At) {
					j.At, j.Country, j.State = w.At, w.Country, w.Reason
					if w.Status == history.GoogleRegionObserved {
						j.LastValid, j.State = w.At, "ok"
						if w.Country != g.GoogleCountry {
							j.State = "mismatch"
						}
					} else if j.State == "" {
						j.State = "unknown"
					}
				}
				add(j, probe.GoogleCountryReadLimit, 2*time.Minute)
			}
			var row LedgerGroup
			if i < len(groups) {
				row = groups[i] // managed groups are first in config order
			}
			country("", row.MemberGoogle)
			if g.Chain != "" {
				country(g.Chain, row.FinalGoogle)
			}
		}
		if cfg.Schedule.ActiveInterval > 0 {
			quick := job("quick", "")
			if started.After(quick.At) {
				quick.Next = started.Add(cfg.Schedule.ActiveInterval)
			}
			add(quick, cfg.Speed.QuickBytes, 5*time.Minute)
		}
		sweep := job("sweep", "")
		if !past.LastSweep.IsZero() {
			sweep.Next = past.LastSweep.Add(cfg.Schedule.FullInterval)
		}
		add(sweep, cfg.Speed.SweepBytes, 5*time.Minute)
		if cfg.LongConnection.Scheduled(g.Name) {
			test := job("stability", "")
			if !test.At.IsZero() && running && test.State != "running" && test.State != "interrupted" {
				test.Next = test.At.Add(cfg.LongConnection.Interval)
			}
			add(test, guard.IdleGrant, cfg.LongConnection.Idle+5*time.Minute)
		}
	}
	if cfg.AppWatch.Enabled {
		app := history.JobStatus{Kind: "appWatch", Group: "Antigravity", State: "waiting"}
		if old, ok := jobs[app.Key()]; ok && !old.At.Before(started) {
			app = old
		}
		if running && !app.At.IsZero() && now.Sub(app.At) > 2*time.Minute {
			app.State = "interrupted"
		}
		add(app, 0, 0)
	}
	return result
}

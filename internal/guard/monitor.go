package guard

import (
	"context"
	"errors"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

// Preserve the last success before the heartbeat aggregate is overwritten.
// Successful pulses incur no extra file write and keep the v1 ledger intact.
func (d *daemonRuntime) recordPulseFailure(ctx context.Context, g config.Group, state string) {
	if ctx.Err() != nil || d.runner.Store == nil {
		return
	}
	j := history.JobStatus{Group: g.Name, Kind: "heartbeat", State: state,
		Next: time.Now().Add(d.runner.Cfg.Schedule.HeartbeatInterval)}
	if past, err := d.runner.Store.ReadOnlySnapshot(); err == nil {
		for _, p := range past.Heartbeats {
			if p.Scope == g.ProbeTarget() && p.LastError == "" {
				j.LastValid = p.LastAt
			}
		}
	}
	d.runner.recordJob(ctx, j)
}

func (r *Runner) recordJob(ctx context.Context, j history.JobStatus) {
	if ctx.Err() != nil || r.Store == nil {
		return
	}
	if j.At.IsZero() {
		j.At = time.Now().UTC()
	}
	j.Next = j.Next.UTC()
	if err := r.Store.RecordJob(ctx, j); err != nil && ctx.Err() == nil {
		r.logWarn("save monitor status failed", "job", j.Kind, "error", err)
	}
}

func (r *Runner) recordSpeedJob(ctx context.Context, kind, group string, samples []model.Sample, total int, err error, next time.Time) {
	count := 0
	for _, s := range samples {
		if s.Mbps > 0 && s.Error == "" && s.Failures == 0 {
			count++
		}
	}
	state := "ok"
	switch {
	case errors.Is(err, history.ErrBudget):
		state = "budget"
	case count == 0:
		state = "failed"
	case err != nil || count != total:
		state = "partial"
	}
	r.recordJob(ctx, history.JobStatus{Kind: kind, Group: group, State: state, Count: count, Total: total, Next: next})
}

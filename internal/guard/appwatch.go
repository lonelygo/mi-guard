package guard

import (
	"context"
	"time"

	"github.com/lonelygo/mi-guard/internal/appwatch"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

// Mihomo orders chains from leaf to last matching group. Only a direct
// managed selector adjacent to the leaf can give us an unambiguous node.
func (r *Runner) appRoutes(snapshot mihomo.TrafficSnapshot) []appwatch.Route {
	var routes []appwatch.Route
	for _, c := range snapshot.Connections {
		a := appwatch.Route{Process: c.Metadata.Process, Host: c.Metadata.Host, StartedAt: c.Start}
		if !a.Matches() {
			continue
		}
		if len(c.Chains) > 1 {
			if _, ok := r.Managed(c.Chains[1]); ok {
				a.Group, a.Node = c.Chains[1], c.Chains[0]
			}
		}
		routes = append(routes, a)
	}
	return routes
}

func (d *daemonRuntime) appWatchLoop(ctx context.Context) {
	defer d.wg.Done()
	r := d.runner
	watch := appwatch.New(r.Cfg.AppWatch.LogPath)
	var lastState string
	var recorded time.Time
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		traffic, trafficErr := r.Core.ActiveTraffic(pollCtx)
		cancel()
		if trafficErr != nil {
			traffic = mihomo.TrafficSnapshot{}
		}
		incidents, err := watch.Poll(time.Now(), r.appRoutes(traffic))
		state := "ok"
		switch {
		case err != nil:
			state = "logError"
		case !watch.Available():
			state = "logMissing"
		case trafficErr != nil:
			state = "route"
		}
		if state == "logError" && lastState != state {
			r.logWarn("cannot read Antigravity log; observation paused")
		}
		if len(incidents) > 0 {
			exits, _ := r.Store.LatestExits(ctx)
			for _, i := range incidents {
				e := history.StabilityEvent{At: i.Start.UTC(), End: i.End.UTC(), Kind: history.StabilityApp, Sequence: i.Sequence, Group: i.Group, Node: i.Node, Attempts: i.Attempts, Errors: i.Errors}
				if i.Node != "" {
					attachRecentIP(&e, exits)
				}
				if err := r.Store.RecordStability(ctx, e); err != nil && ctx.Err() == nil {
					state = "history"
					r.logWarn("cannot store application incident", "error", err)
				}
			}
		}
		if state != lastState || time.Since(recorded) >= time.Minute {
			lastState, recorded = state, time.Now().UTC()
			r.recordJob(ctx, history.JobStatus{Kind: "appWatch", Group: "Antigravity", State: state, At: recorded})
		}
		if !waitContext(ctx, 5*time.Second) {
			return
		}
	}
}

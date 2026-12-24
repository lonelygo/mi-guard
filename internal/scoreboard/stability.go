package scoreboard

import (
	"slices"

	"github.com/lonelygo/mi-guard/internal/history"
)

// Active probes and passive observations have different denominators.
// In particular, a missing business incident is not evidence of success.
type Stability struct {
	IdleOK       int                      `json:"idleOK"`
	IdleLost     int                      `json:"idleLost"`
	PingOK       int                      `json:"pingOK"`
	PingLost     int                      `json:"pingLost"`
	Inconclusive int                      `json:"inconclusive"`
	Incidents    int                      `json:"incidents"`
	Attempts     int                      `json:"attempts"`
	Recent       []history.StabilityEvent `json:"recent"`
	Targets      []TargetStats            `json:"targets,omitempty"`
}

// Keep one representative measurement per target and mode. The bounded
// Recent list may otherwise hide a rare PING comparison or older target.
type TargetStats struct {
	Latest  history.StabilityEvent `json:"latest"`
	OK      int                    `json:"ok"`
	Lost    int                    `json:"lost"`
	Unknown int                    `json:"unknown"`
}

func (x *Stability) observeTarget(e history.StabilityEvent) {
	if e.Kind == history.StabilityApp || e.Target == "" {
		return
	}
	i := slices.IndexFunc(x.Targets, func(t TargetStats) bool {
		return t.Latest.Kind == e.Kind && t.Latest.Target == e.Target &&
			t.Latest.RequestedMS == e.RequestedMS && t.Latest.PingMS == e.PingMS
	})
	if i < 0 {
		i = len(x.Targets)
		x.Targets = append(x.Targets, TargetStats{Latest: e})
	}
	t := &x.Targets[i]
	if e.At.After(t.Latest.At) {
		t.Latest = e
	}
	switch {
	case e.Outcome == "ok":
		t.OK++
	case e.Disconnected():
		t.Lost++
	default:
		t.Unknown++
	}
}

func observeStability(dest **Stability, e history.StabilityEvent) {
	if *dest == nil {
		*dest = &Stability{}
	}
	x := *dest
	switch {
	case e.Kind == history.StabilityApp:
		x.Incidents++
		x.Attempts += e.Attempts
	case e.Outcome == "ok":
		if e.Kind == history.StabilityIdle {
			x.IdleOK++
		} else {
			x.PingOK++
		}
	case e.Disconnected():
		if e.Kind == history.StabilityIdle {
			x.IdleLost++
		} else {
			x.PingLost++
		}
	default:
		x.Inconclusive++
	}
	if len(x.Recent) < 6 || e.At.After(x.Recent[len(x.Recent)-1].At) {
		x.Recent = append(x.Recent, e)
		slices.SortStableFunc(x.Recent, func(a, b history.StabilityEvent) int { return b.At.Compare(a.At) })
		if len(x.Recent) > 6 {
			x.Recent = x.Recent[:6]
		}
	}
}

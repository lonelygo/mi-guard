package scoreboard

import (
	"github.com/lonelygo/mi-guard/internal/history"
	"slices"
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
	case (e.Outcome == "closed" || e.Outcome == "tls_record") && e.IdleMS > 0:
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

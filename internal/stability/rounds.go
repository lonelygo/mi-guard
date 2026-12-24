// Package stability interprets recorded idle probes. Its output is advisory
// and deliberately independent of the selection policy.
package stability

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

const (
	RequiredRounds = 3
	minimumIdleMS  = 75_000
)

type Round struct {
	ID       string                   `json:"id"`
	At       time.Time                `json:"at"`
	Kind     string                   `json:"kind"`
	Expected int                      `json:"expected"`
	Readings []history.StabilityEvent `json:"readings"`
}

type Review struct {
	RouteID        string     `json:"routeID"`
	LastRound      string     `json:"lastRound,omitempty"`
	LastAt         time.Time  `json:"lastAt"`
	LastLoss       *time.Time `json:"lastLoss,omitempty"`
	LossMS         int64      `json:"lossMs,omitempty"`
	Streak         int        `json:"streak"`
	State          string     `json:"state"` // lost, unknown, observed, passing, passed, recovered
	knownIP        string
	comparableLoss bool
}

type Analysis struct {
	Recent []Round
	Nodes  map[string]*Review
}

// RouteID is a stable notification deep link, scoped to the selector, never
// an indication that another node or even another group shares this path.
func RouteID(group, node string) string {
	sum := sha256.Sum256([]byte(group + "\x00" + node))
	return fmt.Sprintf("idle-%x", sum[:16])
}

func host(raw string) string {
	return strings.TrimSuffix(strings.ToLower(raw), ":443")
}

// Analyze uses explicit sweep IDs. Older probes may establish a disconnect,
// but are never combined by timestamp to manufacture a successful round.
func Analyze(group string, cfg config.LongConnection, records []history.StabilityEvent) Analysis {
	targets := make(map[string]bool, len(cfg.Targets))
	for _, raw := range cfg.Targets {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			targets[host(u.Host)] = true
		}
	}
	var rounds []*Round
	byID := make(map[string]*Round)
	for _, e := range records {
		if e.Group != group || (e.Kind != history.StabilityIdle && e.Kind != history.StabilityPing) {
			continue
		}
		if e.RoundID == "" || e.RoundAt == nil {
			if e.Kind == history.StabilityIdle {
				rounds = append(rounds, &Round{At: e.At, Kind: e.Kind, Readings: []history.StabilityEvent{e}})
			}
			continue
		}
		r := byID[e.RoundID]
		if r == nil {
			r = &Round{ID: e.RoundID, At: *e.RoundAt, Kind: e.Kind, Expected: e.RoundSize}
			byID[e.RoundID] = r
			rounds = append(rounds, r)
		}
		r.Readings = append(r.Readings, e)
	}
	slices.SortFunc(rounds, func(a, b *Round) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID))
	})
	result := Analysis{Nodes: make(map[string]*Review)}
	for _, r := range rounds {
		slices.SortFunc(r.Readings, func(a, b history.StabilityEvent) int {
			return cmp.Or(cmp.Compare(a.Node, b.Node), cmp.Compare(a.Target, b.Target), a.At.Compare(b.At))
		})
		if r.Kind != history.StabilityIdle {
			continue
		}
		for rest := r.Readings; len(rest) > 0; {
			node := rest[0].Node
			n := 1
			for n < len(rest) && rest[n].Node == node {
				n++
			}
			if result.Nodes[node] == nil {
				result.Nodes[node] = &Review{RouteID: RouteID(group, node)}
			}
			result.Nodes[node].observe(*r, rest[:n], cfg.Idle.Milliseconds(), targets)
			rest = rest[n:]
		}
	}
	// Retain two independent comparisons per mode even when manual PINGs
	// are interleaved with a long sequence of scheduled silent sweeps.
	kept := map[string]int{}
	for i := len(rounds) - 1; i >= 0; i-- {
		r := rounds[i]
		if r.ID != "" && kept[r.Kind] < 2 {
			result.Recent = append(result.Recent, *r)
			kept[r.Kind]++
		}
	}
	return result
}

func (s *Review) observe(r Round, rows []history.StabilityEvent, idle int64, targets map[string]bool) {
	// Count per node. Partial results on another node cannot turn a failure
	// into a success or invalidate this node's own complete observations.
	qualifying := r.ID != "" && len(targets) >= 2 && idle >= minimumIdleMS
	ok := qualifying && len(rows) == len(targets)
	seen := make(map[string]bool, len(rows))
	var loss *history.StabilityEvent
	var ip string
	overlap := r.At.Before(s.LastAt)
	s.LastRound = r.ID
	for i := range rows {
		e := &rows[i]
		key := host(e.Target)
		if e.Kind != history.StabilityIdle || e.PingMS != 0 || e.RoundAt == nil || !e.RoundAt.Equal(r.At) ||
			e.TargetCount != len(targets) || e.RoundSize != r.Expected || !targets[key] || seen[key] ||
			e.RequestedMS != idle || e.Outcome != "ok" || e.IdleMS < idle {
			ok = false
		}
		seen[key] = true
		if e.Disconnected() && (loss == nil || e.At.After(loss.At)) {
			loss = e
		}
		if e.IP != "" {
			if ip != "" && ip != e.IP {
				ok = false
			}
			ip = e.IP
		}
		if e.End.After(s.LastAt) {
			s.LastAt = e.End
		}
	}
	if !ok || overlap || ip != "" && s.knownIP != "" && ip != s.knownIP {
		s.Streak, s.knownIP = 0, ""
	}
	switch {
	case loss != nil:
		s.LastLoss, s.LossMS, s.State = &loss.At, loss.IdleMS, "lost"
		s.comparableLoss = targets[host(loss.Target)] && loss.RequestedMS == idle
	case !qualifying && len(rows) > 0 &&
		!slices.ContainsFunc(rows, func(e history.StabilityEvent) bool { return e.Outcome != "ok" }):
		s.State = "observed"
	case !ok:
		s.State = "unknown"
	default:
		if ip != "" {
			s.knownIP = ip
		}
		s.Streak++
		s.State = "passing"
		if s.Streak >= RequiredRounds {
			s.State = "passed"
			if s.LastLoss != nil && s.comparableLoss {
				s.State = "recovered"
			}
		}
	}
}

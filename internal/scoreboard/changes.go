package scoreboard

import (
	"slices"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
)

type Transition struct {
	At      time.Time `json:"at"`
	Before  string    `json:"before"`
	After   string    `json:"after"`
	FromIP  string    `json:"fromIP"`
	ToIP    string    `json:"toIP"`
	Source  string    `json:"source"`
	Trigger string    `json:"trigger,omitempty"`
}

func (g *Group) compareChanges(in Input, active, changes []history.ScoreEvent) {
	// Preserve legacy switches as unverified. A preflight candidate is never
	// evidence that an application actually used the new address.
	var list []Transition
	for _, e := range changes {
		list = append(list, Transition{At: e.At, Before: e.Before, After: e.Node, Source: e.Source})
	}
	slices.SortFunc(list, func(a, b Transition) int { return a.At.Compare(b.At) })
	n := len(list)
	for _, d := range in.Decisions {
		if d.Group != g.Name || d.Action != "switched" || !validName(d.Before) || !validName(d.After) || d.Before == d.After || d.At.Before(in.From) || !d.At.Before(in.Until) {
			continue
		}
		matched := false
		for i := 0; i < n; i++ {
			t := &list[i]
			if t.Before == d.Before && t.After == d.After && !t.At.Before(d.At) && t.At.Sub(d.At) < 10*time.Minute && t.Source == "guard" {
				t.Source = d.Source
				t.Trigger = d.Trigger
				matched = true
				break
			}
		}
		if !matched {
			list = append(list, Transition{At: d.At, Before: d.Before, After: d.After, Source: history.ScoreDecision, Trigger: d.Trigger})
		}
	}
	slices.SortFunc(list, func(a, b Transition) int { return a.At.Compare(b.At) })
	slices.SortFunc(active, func(a, b history.ScoreEvent) int { return a.At.Compare(b.At) })
	// Compare only the adjacent in-use readings in each uninterrupted tenure.
	// Missing Trace, another change or a long gap leaves the pair unverified.
	horizon := in.Config.Schedule.GoogleInterval + 5*time.Minute
	if in.Config.Schedule.GoogleInterval <= 0 {
		horizon = 35 * time.Minute
	}
	j := 0
	for i := 0; i <= len(list); i++ {
		first := j
		for j < len(active) && (i == len(list) || active[j].At.Before(list[i].At)) {
			if j > first {
				a, b := active[j-1], active[j]
				if a.Node == b.Node && a.IP != "" && b.IP != "" && a.IP != b.IP && b.At.Sub(a.At) <= horizon {
					g.Drifts++
				}
			}
			j++
		}
		if first == j {
			continue
		}
		if i > 0 {
			t := &list[i-1]
			e := active[first]
			if t.Source != history.ScoreDecision && e.Node == t.After && e.At.Sub(t.At) <= horizon && e.TraceAt != nil && !e.TraceAt.Before(t.At) {
				t.ToIP = e.IP
			}
		}
		if i < len(list) {
			t := &list[i]
			e := active[j-1]
			if t.Source != history.ScoreDecision && e.Node == t.Before && t.At.Sub(e.At) <= horizon {
				t.FromIP = e.IP
			}
		}
	}
	g.Switches = len(list)
	for i := len(list) - 1; i >= 0; i-- {
		t := list[i]
		switch {
		case t.FromIP == "" || t.ToIP == "":
			g.Unverified++
		case t.FromIP == t.ToIP:
			g.Same++
		default:
			g.Changed++
		}
		if len(g.Transitions) < 60 {
			g.Transitions = append(g.Transitions, t)
		}
	}
}

package history

import (
	"crypto/sha256"
	"fmt"
	"time"
)

// Each member is an independently verified pair of Trace observations. A
// survey of four nodes sharing an address produces one event with four pairs.
type ExitChange struct {
	ID      string             `json:"id"`
	At      time.Time          `json:"at"`
	Before  string             `json:"before"`
	After   string             `json:"after"`
	Chain   string             `json:"chain,omitempty"`
	Members []ExitChangeMember `json:"members"`
}

type ExitChangeMember struct {
	Previous ExitObservation `json:"previous"`
	Current  ExitObservation `json:"current"`
	Source   string          `json:"source"`
}

const ExitChangeWindow = 90 * time.Second

func NewExitChange(m ExitChangeMember) ExitChange {
	o := m.Current
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s\x00%s", o.At.UnixNano(), o.Group, o.Chain, o.Node, m.Previous.IP, o.IP)))
	return ExitChange{ID: fmt.Sprintf("ip-%x", sum[:16]), At: o.At, Before: m.Previous.IP, After: o.IP, Chain: o.Chain, Members: []ExitChangeMember{m}}
}

// CanMerge is also used by the read-only reconstruction of pre-1.0 history.
// A return to the old address on the same node starts another episode.
func (e ExitChange) CanMerge(m ExitChangeMember) bool {
	o := m.Current
	if o.At.Before(e.At) || o.At.Sub(e.At) >= ExitChangeWindow || e.Chain != o.Chain || e.Before != m.Previous.IP || e.After != o.IP {
		return false
	}
	for _, item := range e.Members {
		if item.Current.Node == o.Node {
			return false
		}
	}
	return true
}

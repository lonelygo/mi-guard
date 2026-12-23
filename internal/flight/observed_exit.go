package flight

import (
	"context"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

// This is the last trace for a selector/member pair, never a claim about
// the source address a particular destination saw on a specific connection.
type observedExit struct {
	At      time.Time `json:"at"`
	IP      string    `json:"ip"`
	Country string    `json:"country,omitempty"`
	Colo    string    `json:"colo,omitempty"`
}
type exitKey struct{ group, node string }
type foregroundExits struct {
	refreshed time.Time
	byPath    map[exitKey]*observedExit
}

// Only the interactive --connections reader uses this cache. No traffic
// probes, IP lookups or additional storage are required for the inspector.
func (c *foregroundExits) refresh(ctx context.Context, store *history.Store, direct map[string]bool, now time.Time) {
	if len(direct) == 0 || (!now.Before(c.refreshed) && now.Sub(c.refreshed) < 10*time.Second) {
		return
	}
	c.refreshed = now
	c.byPath = make(map[exitKey]*observedExit)
	read, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	rows, err := store.LatestExits(read)
	if err != nil {
		return
	}
	for _, row := range rows {
		if !direct[row.Group] || row.Chain != "" || row.Node == "" || row.At.After(now) || now.Sub(row.At) > history.StabilityIPMaxAge {
			continue
		}
		if ip, ok := model.CanonicalPublicIP(row.IP); !ok || ip != row.IP {
			continue
		}
		c.byPath[exitKey{row.Group, row.Node}] = &observedExit{At: row.At, IP: row.IP, Country: row.Country, Colo: row.Colo}
	}
}

func (c *foregroundExits) lookup(chains []string, now time.Time) *observedExit {
	if len(chains) < 2 || len(c.byPath) == 0 {
		return nil
	}
	// Mihomo reports the outbound leaf first, followed by its immediate
	// selector. Don't attribute other groups sharing a leaf or a dialer.
	switch strings.ToUpper(chains[0]) {
	case "", "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return nil
	}
	row := c.byPath[exitKey{chains[1], chains[0]}]
	if row == nil || row.At.After(now) || now.Sub(row.At) > history.StabilityIPMaxAge {
		return nil
	}
	return row
}

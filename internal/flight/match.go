package flight

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
)

// Keep the same semantics as the live map's isBusinessMatch. The name of a
// fallback group alone is not evidence: explicit rules may also use it.
func businessMatch(c *mihomo.TrafficConnection) bool {
	return !strings.EqualFold(c.Metadata.Inbound, "INNER") &&
		(strings.EqualFold(c.Rule, "MATCH") || strings.EqualFold(c.Rule, "FINAL"))
}

func matchPeer(c *mihomo.TrafficConnection) history.MatchPeer {
	peer := history.MatchPeer{
		Destination: liveDestination(c),
		Process:     connectionProcess(c),
		Application: bundleName(c.Metadata.ProcessPath),
	}
	switch network := strings.ToUpper(c.Metadata.Network); network {
	case "TCP", "UDP", "QUIC":
		peer.Network = network
	}
	// Preserve an observed public address beside a hostname. Never substitute
	// the proxy peer, a new DNS answer, a scoped address or a local fake IP.
	if model.PublicPeerIP(c.Metadata.Destination) != "" {
		peer.Resolved = liveResolvedDestination(c, peer.Destination)
	}
	host := peer.Destination
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if _, err := netip.ParseAddr(host); err == nil && model.PublicPeerIP(host) == "" {
		peer.Destination, peer.Resolved = peer.Resolved, ""
	}
	for _, name := range []*string{&peer.Process, &peer.Application} {
		if strings.ContainsAny(*name, "/\\?#@") || *name == "." || *name == ".." {
			*name = ""
		}
	}
	return peer
}

// Run even when the recorder is turned off or the controller is unreachable.
// A disabled collector must not extend an earlier opt-in's retention.
func MaintainMatchHistory(ctx context.Context, store *history.Store, log *slog.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := store.PruneMatchHistory(ctx); err != nil && ctx.Err() == nil {
			log.Warn("could not expire MATCH history", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

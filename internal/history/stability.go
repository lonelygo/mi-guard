package history

import (
	"regexp"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

const (
	StabilityApp      = "antigravity"
	StabilityIdle     = "idle"
	StabilityPing     = "ping"
	StabilityIPMaxAge = 30 * time.Minute
)

// StabilityEvent carries no request IDs, request text, errors or log lines.
// TraceAt is the time of a separate, earlier direct-IP observation. It cannot
// prove the address used by an individual application stream.
type StabilityEvent struct {
	At           time.Time      `json:"at"`
	End          time.Time      `json:"end"`
	Kind         string         `json:"kind"`
	RoundID      string         `json:"roundID,omitempty"`
	RoundAt      *time.Time     `json:"roundAt,omitempty"`
	RoundSize    int            `json:"roundSize,omitempty"`
	TargetCount  int            `json:"targetCount,omitempty"`
	Sequence     uint32         `json:"sequence,omitempty"`
	Group        string         `json:"group,omitempty"`
	Node         string         `json:"node,omitempty"`
	Protocol     string         `json:"protocol,omitempty"`
	IP           string         `json:"ip,omitempty"`
	TraceCountry string         `json:"traceCountry,omitempty"`
	TraceAt      *time.Time     `json:"traceAt,omitempty"`
	EntryIP      string         `json:"entryIP,omitempty"`
	EntryCountry string         `json:"entryCountry,omitempty"` // Offline enrichment for display only.
	Target       string         `json:"target,omitempty"`
	RequestedMS  int64          `json:"requestedMs,omitempty"`
	PingMS       int64          `json:"pingMs,omitempty"`
	IdleMS       int64          `json:"idleMs,omitempty"`
	Bytes        int64          `json:"bytes,omitempty"`
	Outcome      string         `json:"outcome,omitempty"`
	Attempts     int            `json:"attempts,omitempty"`
	Errors       map[string]int `json:"errors,omitempty"`
}

var stabilityHost = regexp.MustCompile(`^[a-zA-Z0-9.:[\]_-]{1,260}$`)
var stabilityRoundID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (e StabilityEvent) Disconnected() bool {
	return e.IdleMS > 0 && (e.Outcome == "closed" || e.Outcome == "tls_record")
}

func (e StabilityEvent) valid() bool {
	if e.RoundID != "" || e.RoundAt != nil || e.RoundSize != 0 || e.TargetCount != 0 {
		if e.Kind == StabilityApp || !stabilityRoundID.MatchString(e.RoundID) || e.RoundAt == nil ||
			e.RoundAt.IsZero() || e.RoundAt.After(e.At) || e.TargetCount < 1 || e.TargetCount > 8 ||
			e.RoundSize < e.TargetCount || e.RoundSize%e.TargetCount != 0 {
			return false
		}
	}
	if e.EntryCountry != "" || e.EntryIP != "" && (e.Kind == StabilityApp || model.PublicPeerIP(e.EntryIP) != e.EntryIP) {
		return false
	}
	if code, ok := model.NormalizeExitCountry(e.TraceCountry); !ok || code != e.TraceCountry || e.TraceCountry != "" && e.IP == "" {
		return false
	}
	if e.At.IsZero() || e.End.Before(e.At) || e.Bytes < 0 || e.IdleMS < 0 {
		return false
	}
	if (e.Group != "" || e.Node != "" || e.IP != "" || e.Kind != StabilityApp) && !validScoreRoute(e.Group, "", e.Node) {
		return false
	}
	if e.IP != "" || e.TraceAt != nil {
		if ip, ok := model.CanonicalPublicIP(e.IP); !ok || ip != e.IP || e.TraceAt == nil || e.TraceAt.After(e.At) || e.At.Sub(*e.TraceAt) > StabilityIPMaxAge {
			return false
		}
	}
	if e.Protocol != "" && !stabilityHost.MatchString(e.Protocol) {
		return false
	}
	if e.Kind == StabilityApp {
		total := 0
		for k, n := range e.Errors {
			switch k {
			case "eof", "tls_record", "reset", "timeout":
			default:
				return false
			}
			if n <= 0 {
				return false
			}
			total += n
		}
		return total == e.Attempts && total > 0 && e.Target == "" && e.Outcome == "" && e.RequestedMS == 0 && e.IdleMS == 0 && e.PingMS == 0 && e.Bytes == 0
	}
	if e.Kind != StabilityIdle && e.Kind != StabilityPing || e.PingMS < 0 || (e.Kind == StabilityPing) != (e.PingMS > 0) || e.PingMS >= e.RequestedMS || !stabilityHost.MatchString(e.Target) || e.Attempts != 0 || len(e.Errors) != 0 {
		return false
	}
	switch e.Outcome {
	case "ok", "closed", "tls_record", "canceled", "timeout", "dial", "budget", "unsupported", "protocol", "goaway":
		return true
	}
	return false
}

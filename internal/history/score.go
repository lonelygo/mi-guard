package history

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

// Only verified readings may carry a public IP. Country evidence is still
// useful at node level when the optional Trace request could not be completed.
const (
	ScoreCurrent   = "current"
	ScoreCandidate = "candidate"
	ScoreManual    = "manual"
	ScoreSnapshot  = "snapshot"
	ScoreSurvey    = "survey"
	ScoreDecision  = "decision"

	ScoreExit      = "exit"
	ScoreSwitch    = "switch"
	ScoreSweep     = "sweep"
	ScoreRetention = 93 * 24 * time.Hour
	PulseInterval  = 15 * time.Minute
)

// ScoreEvent keeps the same observation time for retries, including the
// instant of the Google response when the two probes ran together.
type ScoreEvent struct {
	EntryIP      string     `json:"entryIP,omitempty"`
	EntryCountry string     `json:"entryCountry,omitempty"` // offline lookup at display time
	At           time.Time  `json:"at"`
	Kind         string     `json:"kind"`
	Group        string     `json:"group"`
	Chain        string     `json:"chain,omitempty"`
	Node         string     `json:"node"`
	Source       string     `json:"source,omitempty"`
	IP           string     `json:"ip,omitempty"`
	CF           string     `json:"cf,omitempty"`
	Colo         string     `json:"colo,omitempty"`
	TraceAt      *time.Time `json:"traceAt,omitempty"`
	Google       string     `json:"google,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Before       string     `json:"before,omitempty"`
	Provider     string     `json:"provider,omitempty"`
	Target       string     `json:"target,omitempty"`
	Bytes        int64      `json:"bytes,omitempty"`
	Mbps         float64    `json:"mbps,omitempty"`
	DelayMS      int        `json:"delayMs,omitempty"`
}

type ScorePulse struct {
	Group, Chain, Node          string
	Attempts, Failures, TotalMS int64
}

type ScoreHistory struct {
	Events []ScoreEvent
	Pulses []ScorePulse
}

func scoreExit(o ExitObservation, source string) ScoreEvent {
	e := ScoreEvent{Kind: ScoreExit, Group: o.Group, Chain: o.Chain, Node: o.Node, Source: source, At: o.At, IP: o.IP, CF: o.Country, Colo: o.Colo}
	if o.IP != "" {
		e.TraceAt = &o.At
		if o.Chain == "" {
			e.EntryIP = model.PublicPeerIP(o.EntryIP)
		}
	}
	if g := o.Google; g != nil {
		e.At, e.Google, e.Reason = g.At, g.Country, g.Reason
		if g.Status == GoogleRegionUnknown && e.Reason == "" {
			e.Reason = "unknown"
		}
	}
	return e
}

// A v0.7.5 lookup joins the latest Trace with a Google result by address.
// A refreshed Trace may no longer be the one used for that lookup. Keep
// the stored address, but do not pair the two country codes in that case.
func legacyScores(o ExitObservation) []ScoreEvent {
	e := scoreExit(o, ScoreSnapshot)
	if o.Google == nil || (!e.At.Before(o.At) && e.At.Sub(o.At) <= 30*time.Second) {
		return []ScoreEvent{e}
	}
	e.CF, e.Colo, e.TraceAt, e.EntryIP = "", "", nil, ""
	o.Google = nil
	return []ScoreEvent{e, scoreExit(o, ScoreSnapshot)}
}

func validScoreRoute(group, chain, node string) bool {
	_, g := exitIdentity(group, false)
	_, c := exitIdentity(chain, true)
	_, n := exitIdentity(node, false)
	return g == nil && c == nil && n == nil
}

func (s *Store) RecordRegionOnly(ctx context.Context, group, chain, node, source string, google GoogleRegionObservation) error {
	g, err := normalizeGoogleRegionObservation(google)
	if err != nil {
		return err
	}
	return s.saveScores(ctx, []ScoreEvent{scoreExit(ExitObservation{Group: group, Chain: chain, Node: node, Google: &g}, source)})
}

// Keep comparable scheduled measurements beyond the rolling JSON sample
// window. Never include transport diagnostics, URLs or downloaded payloads.
func (s *Store) RecordSweeps(ctx context.Context, group string, fresh []model.Sample) error {
	var entries []ScoreEvent
	for _, sample := range fresh {
		if sample.Kind != "sweep" || sample.Scope != "front" || !sample.Profile.Known() || sample.Profile.Streams != 1 {
			continue
		}
		e := ScoreEvent{Kind: ScoreSweep, Group: group, At: sample.At.UTC(), Node: sample.Node, Provider: sample.Provider, Target: sample.Profile.Target, Bytes: sample.Profile.TotalBytes}
		_, hashErr := hex.DecodeString(e.Target)
		if _, err := exitIdentity(e.Provider, true); err != nil || len(e.Target) != 64 || hashErr != nil {
			continue
		}
		if sample.Error == "" && sample.Failures == 0 && sample.Mbps > 0 {
			e.Mbps = sample.Mbps
		}
		if ms, ok := sample.ProbeLatency(); ok {
			e.DelayMS = ms
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return nil
	}
	return s.saveScores(ctx, entries)
}

func (s *Store) RecordPulse(ctx context.Context, group, chain string, sample model.Sample) error {
	if !validScoreRoute(group, chain, sample.Node) || sample.At.IsZero() || sample.Kind != "heartbeat" {
		return errors.New("invalid heartbeat observation")
	}
	pulse := ScorePulse{Group: group, Chain: chain, Node: sample.Node, Attempts: 1}
	if sample.Error != "" || sample.Failures != 0 {
		pulse.Failures = 1
	} else {
		pulse.TotalMS = int64(max(0, sample.LatencyMS))
	}
	return s.addPulse(ctx, sample.At.UTC().Truncate(PulseInterval), pulse)
}

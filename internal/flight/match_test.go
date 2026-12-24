package flight

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

func TestMatchSamplingOnlyAggregatesFallbackBusinessConnections(t *testing.T) {
	now := time.Now()
	raw := make([]mihomo.TrafficConnection, 6)
	for i, rule := range []string{"Match", "DOMAIN-SUFFIX", "MATCH", "Final", " MATCH", "RuleSet"} {
		c := &raw[i]
		c.ID, c.Rule, c.RulePayload, c.Chains, c.Download, c.Start = string(rune('a'+i)), rule, "sensitive-rule", []string{"SG1", "🐟 漏网之鱼"}, 12, now.Add(-time.Second)
		c.Metadata.Process = "Helper"
		c.Metadata.ProcessPath = "/Users/private/Example.app/Contents/MacOS/Helper"
		c.Metadata.Destination = "1.1.1.1"
		c.Metadata.Port = 443
		c.Metadata.Host = "excluded.example"
		c.Metadata.Network = "tcp"
		c.Metadata.TargetCountries = []string{"NL"}
	}
	raw[0].Metadata.Host = "wanted.example"
	raw[2].Metadata.Inbound = "iNneR"
	raw[3].Metadata.Host = ""
	raw[3].Metadata.Destination = "2606:4700:4700::1111"
	raw[3].Metadata.Process = ""
	raw[3].Metadata.ProcessPath = ""
	raw[3].Chains = []string{"SG1", "renamed"}
	for _, cfg := range []config.FlightMap{{}, {RecordHistory: true}, {RecordMatchDetails: true}, {RecordHistory: true, RecordMatchDetails: true}} {
		m := New(config.Config{FlightMap: cfg}, nil)
		snap := m.project(raw, false)
		rows, details := m.pollDeltas(snapshot{}, snap, now.Add(-10*time.Second), now, raw)
		if len(rows) != 2 {
			t.Fatalf("regional grouping changed: %v", rows)
		}
		if !cfg.RecordMatchDetails || !cfg.RecordHistory {
			if len(details) > 0 {
				t.Fatal("missing consent")
			}
			m.Close()
			continue
		}
		if len(details) != 2 {
			t.Fatalf("wrong rule filter: %+v", details)
		}
		data, _ := json.Marshal(details)
		for _, denied := range []string{"private", "excluded.example", "sensitive-rule", "/Users/"} {
			if strings.Contains(string(data), denied) {
				t.Fatalf("leaked %s", denied)
			}
		}
		for _, required := range []string{"wanted.example:443", "1.1.1.1:443", "[2606:4700:4700::1111]:443", "Example", "Helper", "TCP"} {
			if !strings.Contains(string(data), required) {
				t.Fatalf("missing %s from %s", required, data)
			}
		}
		for _, r := range rows {
			if r.Target != "NL" {
				t.Fatalf("wrong country: %+v", r)
			}
			matched := 0
			for _, d := range details {
				if d.RouteKey == r.MatchKey() {
					matched++
					if d.DownloadBytes != 12 || d.Connections != 1 {
						t.Fatalf("counters %+v", d)
					}
				}
			}
			if matched != 1 {
				t.Fatalf("cross-route mix: %+v", r)
			}
		}
		for _, prev := range []snapshot{nil, snap} {
			_, again := m.pollDeltas(prev, snap, now.Add(-10*time.Second), now, raw)
			if len(again) != 0 {
				t.Fatal("replayed baseline/no delta")
			}
		}
		m.Close()
	}
}

func TestMatchPrivacyAndPartialMetadata(t *testing.T) {
	var c mihomo.TrafficConnection
	c.Metadata.Host = "https://user:secret@private.example/path?token=private"
	c.Metadata.Destination = "198.18.0.3"
	c.Metadata.Peer = "8.8.8.8:1234"
	c.Metadata.Network = "private"
	c.Metadata.ProcessPath = "/Users/private/bin/valid-helper"
	p := matchPeer(&c)
	if p.Destination != "" || p.Resolved != "" || p.Application != "" || p.Network != "" || p.Process != "valid-helper" {
		t.Fatalf("non-target metadata leaked: %+v", p)
	}
	c.Metadata.Host = "files.example"
	c.Metadata.Port = 8443
	c.Metadata.ProcessPath = ""
	c.Metadata.Process = "bad?arg=hidden"
	p = matchPeer(&c)
	if p.Destination != "files.example:8443" || p.Resolved != "" || p.Process != "" {
		t.Fatalf("partial target: %+v", p)
	}
}

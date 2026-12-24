package stability

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

var settings = config.LongConnection{Idle: 75 * time.Second, Targets: []string{"https://a.example", "https://b.example:443/"}}

func sweep(n int) []history.StabilityEvent {
	at := time.Date(2026, 12, 22, n, 0, 0, 0, time.UTC)
	a := history.StabilityEvent{RoundAt: &at, RoundID: fmt.Sprint(n), RoundSize: 2, TargetCount: 2,
		Group: "Stable", Node: "US1", At: at, End: at.Add(76 * time.Second), Kind: "idle", Target: "a.example",
		Outcome: "ok", IdleMS: 75400, RequestedMS: 75000}
	b := a
	b.Target, b.At = "B.example", a.At.Add(time.Second)
	return []history.StabilityEvent{a, b}
}

func samples() []history.StabilityEvent {
	rows := append(append(sweep(0), sweep(1)...), sweep(2)...)
	rows[0].Outcome, rows[0].IdleMS = "closed", 50123
	return append(rows, sweep(3)...)
}

func TestIndependentObservationsAndRecovery(t *testing.T) {
	rows := samples()
	for _, n := range []int{4, 5, 6} {
		ping := sweep(n)
		for i := range ping {
			ping[i].Kind, ping[i].PingMS, ping[i].Outcome = "ping", 20000, "closed"
		}
		rows = append(rows, ping...)
	}
	other := sweep(7)
	other[0].Group, other[1].Kind = "Direct", "antigravity"
	rows = append(rows, other...)
	slices.Reverse(rows)
	result := Analyze("Stable", settings, rows)
	s := result.Nodes["US1"]
	if s.State != "recovered" || s.Streak != 3 || s.LossMS != 50123 || s.LastRound != "3" || s.RouteID == RouteID("Direct", "US1") {
		t.Fatalf("missing recovery %+v", s)
	}
	if len(result.Recent) != 4 || result.Recent[0].ID != "6" || result.Recent[1].ID != "5" || result.Recent[2].ID != "3" || result.Recent[3].ID != "2" {
		t.Fatalf("wrong pairs %+v", result.Recent)
	}
}

func TestNeverPromotePartialOrMixedEvidence(t *testing.T) {
	for _, test := range []struct {
		name  string
		alter func([]history.StabilityEvent) []history.StabilityEvent
	}{
		{"missing", func(r []history.StabilityEvent) []history.StabilityEvent { return slices.Delete(r, 4, 5) }},
		{"different group", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].Group = "Direct"; return r }},
		{"different node", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].Node = "US2"; return r }},
		{"different round", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].RoundID = "other"; return r }},
		{"legacy", func(r []history.StabilityEvent) []history.StabilityEvent {
			r[4].RoundID, r[5].RoundID = "", ""
			return r
		}},
		{"third target", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].Target = "c.example"; return r }},
		{"duplicate", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].Target = "b.example:443"; return r }},
		{"partial config", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].TargetCount = 3; return r }},
		{"other duration", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].RequestedMS = 60000; return r }},
		{"too short", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].IdleMS = 74999; return r }},
		{"timeout", func(r []history.StabilityEvent) []history.StabilityEvent { r[4].Outcome = "timeout"; return r }},
		{"TLS setup", func(r []history.StabilityEvent) []history.StabilityEvent {
			r[4].IdleMS, r[4].Outcome = 0, "tls_record"
			return r
		}},
		{"ping", func(r []history.StabilityEvent) []history.StabilityEvent {
			for i := 4; i < 6; i++ {
				r[i].Kind, r[i].PingMS = "ping", 20000
			}
			return r
		}},
		{"overlap", func(r []history.StabilityEvent) []history.StabilityEvent {
			r[2].End = r[4].At.Add(time.Second)
			return r
		}},
		{"family change", func(r []history.StabilityEvent) []history.StabilityEvent {
			r[2].IP, r[6].IP = "1.1.1.1", "2606:4700:4700::1111"
			return r
		}},
		{"mixed exits", func(r []history.StabilityEvent) []history.StabilityEvent {
			r[4].IP, r[5].IP = "1.1.1.1", "1.0.0.1"
			return r
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := Analyze("Stable", settings, test.alter(samples())).Nodes["US1"]
			if r.State == "recovered" || r.Streak >= RequiredRounds {
				t.Fatal(r)
			}
		})
	}
}

func TestDifferentFailureProfileCannotAnnounceRecovery(t *testing.T) {
	for _, change := range []func(*history.StabilityEvent){
		func(e *history.StabilityEvent) { e.Target = "unrelated.test" },
		func(e *history.StabilityEvent) { e.RequestedMS = 120000 },
	} {
		rows := samples()
		change(&rows[0])
		if r := Analyze("Stable", settings, rows).Nodes["US1"]; r.State != "passed" {
			t.Fatal(r)
		}
	}
	for _, cfg := range []config.LongConnection{
		{Idle: 75 * time.Second, Targets: settings.Targets[:1]},
		{Idle: 60 * time.Second, Targets: settings.Targets},
	} {
		var rows []history.StabilityEvent
		n := len(cfg.Targets)
		for i := range 4 {
			r := sweep(i)[:n]
			for j := range r {
				r[j].RequestedMS, r[j].TargetCount, r[j].RoundSize = cfg.Idle.Milliseconds(), n, n
			}
			if i == 0 {
				r[0].Outcome = "closed"
			}
			rows = append(rows, r...)
		}
		if r := Analyze("Stable", cfg, rows).Nodes["US1"]; r.State != "observed" || r.Streak != 0 {
			t.Fatal(r)
		}
	}
}

func TestLegacyAndProbeOnlyAreNotProofOfRecovery(t *testing.T) {
	rows := samples()
	if r := Analyze("Stable", settings, rows[2:]).Nodes["US1"]; r.State != "passed" || r.LastLoss != nil {
		t.Fatal(r)
	}
	rows[0].RoundID, rows[1].RoundID = "", ""
	if r := Analyze("Stable", settings, rows).Nodes["US1"]; r.State != "recovered" {
		t.Fatal(r)
	}
	for i := range rows {
		rows[i].RoundID = ""
	}
	legacy := Analyze("Stable", settings, rows)
	if len(legacy.Recent) != 0 || legacy.Nodes["US1"].Streak != 0 || legacy.Nodes["US1"].LossMS != 50123 {
		t.Fatal(legacy)
	}
}

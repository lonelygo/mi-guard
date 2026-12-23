package scoreboard

import (
	"github.com/lonelygo/mi-guard/internal/history"
	"testing"
	"time"
)

func TestStabilityIsNotCountryOrSelectionEvidence(t *testing.T) {
	in := fixture()
	in.Config.Groups[0].Exclude = "^a$"
	in.Config.AppWatch.Enabled = true
	in.Config.LongConnection.Idle = 75 * time.Second
	in.History.Events = []history.ScoreEvent{reading(-5, "a", "1.1.1.1", "US")}
	at := end.Add(-time.Minute)
	earlier := at.Add(-time.Minute)
	in.Stability = []history.StabilityEvent{
		{At: at, Group: "US", Node: "a", IP: "1.1.1.1", TraceAt: &earlier, Kind: "idle", Outcome: "closed", IdleMS: 50100},
		{At: at, Group: "US", Node: "a", Kind: "ping", Outcome: "ok"},
		{At: at, Group: "US", Node: "a", Kind: "idle", Outcome: "unsupported"},
		{At: at, Group: "US", Node: "a", Kind: "antigravity", Attempts: 5},
		{At: at, Group: "warp", Node: "a", Kind: "idle", Outcome: "ok"},
		{At: at, Kind: "antigravity", Attempts: 4},
		{At: end, Kind: "antigravity", Attempts: 1},
	}
	b := Build(in)
	a := node(t, b.Groups[0], "a")
	if !a.ProbeOnly || a.Matched != 1 || a.Mismatched != 0 || a.Stability == nil || a.Stability.Incidents != 1 || a.Stability.Attempts != 5 || a.Stability.IdleLost != 1 || a.Stability.IdleOK != 0 || a.Stability.PingOK != 1 || a.Stability.Inconclusive != 1 || b.Unattributed == nil || b.Unattributed.Attempts != 4 {
		t.Fatalf("%+v %+v", a, b.Unattributed)
	}
	if x := b.Groups[0].Addresses[0].Stability; x == nil || x.IdleLost != 1 || x.Incidents != 0 {
		t.Fatalf("wrong IP attribution: %+v", x)
	}
	if node(t, b.Groups[1], "a").Stability.IdleOK != 1 || node(t, b.Groups[2], "a").Stability != nil || node(t, b.Groups[0], "b").Stability != nil {
		t.Fatal("cross-route contamination")
	}
}

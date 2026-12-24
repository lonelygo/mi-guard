package scoreboard

import (
	"fmt"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

func TestExplicitRoundsSeparateConfigEvidenceAndWindow(t *testing.T) {
	in := fixture()
	in.Config.Groups[0].Exclude = "^a$"
	in.Config.LongConnection = config.LongConnection{Groups: []string{"US"}, Interval: 12 * time.Hour, Idle: 75 * time.Second, Targets: []string{"https://one.test", "https://two.test"}}
	in.From = end.Add(-24 * time.Hour)
	for i := 0; i < 4; i++ {
		at := end.Add(-time.Duration(37-12*i) * time.Hour)
		for j, target := range []string{"one.test", "two.test"} {
			e := history.StabilityEvent{Group: "US", Node: "a", Kind: "idle", RoundID: fmt.Sprint(i), RoundAt: &at, RoundSize: 2, TargetCount: 2, At: at, End: at.Add(77 * time.Second), Target: target, RequestedMS: 75000, IdleMS: 75100, Outcome: "ok"}
			if i == 0 && j == 1 {
				e.IdleMS, e.Outcome = 61005, "tls_record"
			}
			in.Stability = append(in.Stability, e)
		}
	}
	in.Stability = append(in.Stability, history.StabilityEvent{Group: "US", Node: "a", Kind: "idle", At: end, Outcome: "closed", IdleMS: 50000})
	b := Build(in)
	g := b.Groups[0]
	if !g.Scheduled || b.Groups[1].Scheduled || b.Groups[2].Scheduled || len(g.Rounds) != 2 || g.Rounds[0].ID != "3" || g.Rounds[1].ID != "2" {
		t.Fatal(g.Rounds)
	}
	r := node(t, g, "a")
	if !r.ProbeOnly || r.Review.State != "recovered" || r.Review.Streak != 3 || r.Review.LossMS != 61005 || r.Stability.IdleOK != 4 || r.Stability.IdleLost != 0 || len(r.Stability.Targets) != 2 || r.Stability.Targets[0].OK != 2 {
		t.Fatal(r.Review, r.Stability)
	}
	in.Config.Groups[0].Exclude = "^b$"
	g = Build(in).Groups[0]
	if a, b := node(t, g, "a"), node(t, g, "b"); a.ProbeOnly || a.Review.State != "recovered" || !b.ProbeOnly || b.Review != nil {
		t.Fatal("config was treated as a measurement")
	}
}

func TestTargetsSurviveRecentLimitWithoutJoiningExitFamilies(t *testing.T) {
	in := fixture()
	ip4, ip6 := "1.1.1.1", "2606:4700:4700::1111"
	in.History.Events = []history.ScoreEvent{reading(-45, "a", ip4, "US"), reading(-12, "a", ip6, "US")}
	for i := range 9 {
		at := end.Add(-time.Duration(i+1) * time.Minute)
		e := history.StabilityEvent{Kind: "idle", At: at, Group: "US", Node: "a", IP: ip6, TraceAt: &at, Target: "normal.test", IdleMS: 75000, RequestedMS: 75000, Outcome: "ok"}
		if i == 8 {
			e.Kind, e.PingMS, e.IP, e.Target = "ping", 20000, ip4, "rare.test"
		}
		in.Stability = append(in.Stability, e)
	}
	g := Build(in).Groups[0]
	s := node(t, g, "a").Stability
	if len(s.Recent) != 6 || len(s.Targets) != 2 || s.Targets[1].Latest.Target != "rare.test" || len(g.Addresses) != 2 {
		t.Fatal(s, g.Addresses)
	}
	for _, ip := range g.Addresses {
		if ip.Name == ip4 && ip.Stability.IdleOK > 0 || ip.Name == ip6 && ip.Stability.PingOK > 0 {
			t.Fatal("different addresses merged")
		}
	}
}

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

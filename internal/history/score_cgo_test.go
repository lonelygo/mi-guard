//go:build cgo

package history

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

func TestScoreEventsHaveIndependentTimeAndRouteIdentity(t *testing.T) {
	ctx := context.Background()
	s := testStore(t, 3)
	base := s.now().UTC().Add(-time.Hour)
	load := func(from, to time.Time) ScoreHistory {
		t.Helper()
		h, err := s.Scores(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if len(load(base, s.now()).Events) != 0 {
		t.Fatal("expected empty history")
	}
	if _, err := os.Stat(s.analyticsPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created a database")
	}
	obs := ExitObservation{Group: "front", Node: "one", At: base, IP: "1.1.1.1", Country: "US", Google: &GoogleRegionObservation{At: base.Add(time.Second), Country: "US", Status: GoogleRegionObserved}}
	save := func(o ExitObservation) {
		t.Helper()
		if err := s.RecordExitFrom(ctx, o, ScoreCurrent); err != nil {
			t.Fatal(err)
		}
	}
	save(obs)
	save(obs)
	chain := obs
	chain.Chain = "warp"
	save(chain)
	next := obs
	next.At = base.Add(time.Minute)
	next.IP = "8.8.8.8"
	next.Google = &GoogleRegionObservation{At: next.At.Add(time.Second), Status: GoogleRegionUnknown, Reason: "timeout"}
	save(next)
	if err := s.RecordExitFrom(ctx, obs, ScoreCurrent); !errors.Is(err, ErrGoogleRegionSuperseded) {
		t.Fatal(err)
	}
	if err := s.RecordRegionOnly(ctx, "front", "", "one", ScoreCandidate, GoogleRegionObservation{At: base.Add(2 * time.Minute), Status: GoogleRegionObserved, Country: "CN"}); err != nil {
		t.Fatal(err)
	}
	h := load(base, s.now())
	if len(h.Events) != 4 {
		t.Fatalf("dedup/paths: %+v", h.Events)
	}
	if v := h.Events[2]; v.IP != "8.8.8.8" || v.Reason != "timeout" || v.Source != ScoreCurrent {
		t.Fatalf("lost unknown: %+v", v)
	}
	if v := h.Events[3]; v.IP != "" || v.Google != "CN" || v.Source != ScoreCandidate {
		t.Fatalf("unpaired reading was linked: %+v", v)
	}
	if got := load(next.Google.At, base.Add(2*time.Minute)); len(got.Events) != 1 {
		t.Fatal("range must be half open", got)
	}
}

func TestScoreLegacyReadAndFirstWrite(t *testing.T) {
	s := testStore(t, 2)
	ctx := context.Background()
	base := s.now().Add(-2 * time.Hour)
	db, _, err := s.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := execSQL(db, googleRegionObservationSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := execChanged(db, "INSERT INTO exit_observations VALUES('group','','old',?,'1.1.1.1','US','IAD','off')", base.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := execChanged(db, "INSERT INTO google_region_observations VALUES('group','','old','1.1.1.1',?,'CN','observed','')", base.Add(time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
	closeAnalytics(db)
	for want := 1; want <= 2; want++ {
		h, err := s.Scores(ctx, base, s.now())
		if err != nil || len(h.Events) != want || h.Events[0].IP != "1.1.1.1" || h.Events[0].Google != "CN" || h.Events[0].Source != ScoreSnapshot {
			t.Fatalf("legacy read %d: %+v, %v", want, h, err)
		}
		if want == 1 {
			db, _, err := s.openAnalytics(false)
			if err != nil {
				t.Fatal(err)
			}
			ok, err := analyticsTableExists(db, "score_events")
			closeAnalytics(db)
			if ok || err != nil {
				t.Fatal("offline query wrote schema", err)
			}
			if err := s.RecordExit(ctx, ExitObservation{At: base.Add(time.Hour), Group: "group", Node: "old", IP: "8.8.8.8", Country: "US"}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestScoreMetricsRetentionAndChanges(t *testing.T) {
	s := testStore(t, 2)
	ctx := context.Background()
	base := s.now().UTC().Add(-time.Hour)
	sample := model.Sample{At: base, Kind: "heartbeat", Node: "A", LatencyMS: 125, Attempts: 1}
	if err := s.RecordPulse(ctx, "US", "", sample); err != nil {
		t.Fatal(err)
	}
	sample.Failures = 1
	sample.At = base.Add(time.Minute)
	sample.Error = "https://secret.invalid"
	if err := s.RecordPulse(ctx, "US", "", sample); err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"A", "A", "B", "B", "C"} {
		if _, err := s.RecordSelection(ctx, "US", n, base.Add(time.Duration(i)*time.Minute), i == 2); err != nil {
			t.Fatal(err)
		}
	}
	h, err := s.Scores(ctx, base, s.now())
	if err != nil || len(h.Events) != 2 || len(h.Pulses) != 1 {
		t.Fatalf("read: %+v %v", h, err)
	}
	if h.Events[0].Before != "A" || h.Events[0].Node != "B" || h.Events[1].Before != "B" || h.Events[1].Node != "C" {
		t.Fatal(h.Events)
	}
	if p := h.Pulses[0]; p.Attempts != 2 || p.Failures != 1 || p.TotalMS != 125 {
		t.Fatal(p)
	}
	s.now = func() time.Time { return base.Add(95 * 24 * time.Hour) }
	sample.At = s.now()
	if err := s.RecordPulse(ctx, "US", "", sample); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Scores(ctx, base, base.Add(time.Hour)); err != nil || len(got.Events)+len(got.Pulses) != 0 {
		t.Fatalf("expired score history %+v %v", got, err)
	}
}

func TestLegacyTraceRefreshDoesNotFabricateCountryPair(t *testing.T) {
	s := testStore(t, 2)
	ctx := context.Background()
	base := s.now().Add(-2 * time.Hour)
	db, _, err := s.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := execSQL(db, googleRegionObservationSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := execChanged(db, "INSERT INTO exit_observations VALUES('group','','old',?,'1.1.1.1','US','IAD','off')", base.Add(time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := execChanged(db, "INSERT INTO google_region_observations VALUES('group','','old','1.1.1.1',?,'CN','observed','')", base.UnixNano()); err != nil {
		t.Fatal(err)
	}
	closeAnalytics(db)
	for range 2 {
		h, err := s.Scores(ctx, base, s.now())
		if err != nil || len(h.Events) != 2 || h.Events[0].CF != "" || h.Events[0].Google != "CN" || h.Events[0].IP != "1.1.1.1" || h.Events[1].Google != "" || h.Events[1].CF != "US" {
			t.Fatalf("an unrelated later CF result counted as simultaneous: %+v %v", h, err)
		}
		if err := s.RecordPulse(ctx, "group", "", model.Sample{Kind: "heartbeat", Node: "old", At: s.now()}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLateDataCannotReenterExpiredScores(t *testing.T) {
	s := testStore(t, 2)
	ctx := context.Background()
	old := s.now().Add(-ScoreRetention - time.Hour)
	if err := s.RecordExit(ctx, ExitObservation{At: old, Group: "group", Node: "old", IP: "8.8.8.8", Country: "US"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordPulse(ctx, "group", "", model.Sample{Kind: "heartbeat", Node: "old", At: old}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRegionOnly(ctx, "group", "", "old", ScoreCurrent, GoogleRegionObservation{At: old, Country: "CN", Status: GoogleRegionObserved}); err != nil {
		t.Fatal(err)
	}
	h, err := s.Scores(ctx, old.Add(-time.Hour), s.now())
	if err != nil || len(h.Events)+len(h.Pulses) > 0 {
		t.Fatalf("stale data reinserted %+v %v", h, err)
	}
}

func TestScoreboardCanReadOldDaemonWritesAfterFirstSurvey(t *testing.T) {
	s := testStore(t, 2)
	ctx := context.Background()
	at := s.now().Add(-time.Hour)
	if err := s.RecordExitFrom(ctx, ExitObservation{Group: "g", Node: "n", At: at, IP: "1.1.1.1", Country: "US"}, ScoreSurvey); err != nil {
		t.Fatal(err)
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := execChanged(db, "UPDATE exit_observations SET at_ns=?,ip='8.8.8.8' WHERE group_name='g'", at.Add(time.Minute).UnixNano()); err != nil {
		t.Fatal(err)
	}
	closeAnalytics(db)
	h, err := s.Scores(ctx, at, s.now())
	if err != nil || len(h.Events) != 2 || h.Events[0].Source != ScoreSurvey || h.Events[1].Source != ScoreSnapshot || h.Events[1].IP != "8.8.8.8" {
		t.Fatalf("lost legacy writer after new schema %+v %v", h, err)
	}
}

//go:build cgo

package history

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

func TestAnalyticsReadOnlyMissingDoesNotCreateFiles(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "missing")
	store := New(filepath.Join(directory, "history.json"), 3, 1)
	decisions, err := store.RecentDecisions(context.Background(), 10)
	if err != nil || decisions != nil {
		t.Fatalf("missing decisions = %#v, %v", decisions, err)
	}
	if _, err := store.DecisionByID(context.Background(), "missing"); !errors.Is(err, ErrDecisionNotFound) {
		t.Fatalf("missing decision error = %v", err)
	}
	buckets, err := store.RouteBuckets(context.Background(), time.Time{}, time.Time{}, RouteMinute)
	if err != nil || buckets != nil {
		t.Fatalf("missing routes = %#v, %v", buckets, err)
	}
	exits, err := store.LatestExits(context.Background())
	if err != nil || exits != nil {
		t.Fatalf("missing exits = %#v, %v", exits, err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only analytics created a directory: %v", err)
	}
}

func TestExitObservationsKeepLatestExactRouteAndCanonicalPublicAddresses(t *testing.T) {
	store := testStore(t, 3)
	ctx := context.Background()
	base := time.Date(2026, time.December, 10, 7, 0, 0, 123, time.UTC)
	observations := []ExitObservation{
		{At: base, Group: "US", Node: "TJ-US2", IP: "1.1.1.1", Country: "us", Colo: "iad", Warp: "OFF"},
		{At: base.Add(time.Minute), Group: "US", Node: "TJ-US2", IP: "8.8.8.8", Country: "US", Colo: "LAX", Warp: "off"},
		{At: base.Add(2 * time.Minute), Group: "US", Chain: "US-WARP", Node: "TJ-US2", IP: "2606:4700:4700::1111", Country: "US", Colo: "SJC", Warp: "on"},
		{At: base.Add(3 * time.Minute), Group: "US", Node: "RL-US2", IP: "9.9.9.9", Country: "US"},
	}
	for _, observation := range observations {
		if err := store.RecordExit(ctx, observation); err != nil {
			t.Fatal(err)
		}
	}
	// An older retry cannot overwrite the most recent exact identity.
	if err := store.RecordExit(ctx, ExitObservation{At: base.Add(30 * time.Second), Group: "US", Node: "TJ-US2", IP: "4.2.2.2"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.LatestExits(ctx)
	if err != nil || len(got) != 3 {
		t.Fatalf("latest exits = %#v, %v", got, err)
	}
	if got[0].Group != "US" || got[0].Chain != "" || got[0].Node != "RL-US2" || got[0].IP != "9.9.9.9" {
		t.Errorf("direct RL identity = %#v", got[0])
	}
	if got[1].Node != "TJ-US2" || got[1].IP != "8.8.8.8" || got[1].Country != "US" || got[1].Colo != "LAX" || got[1].Warp != "off" || !got[1].At.Equal(base.Add(time.Minute)) {
		t.Errorf("latest direct TJ identity = %#v", got[1])
	}
	if got[2].Chain != "US-WARP" || got[2].Node != "TJ-US2" || got[2].IP != "2606:4700:4700::1111" || got[2].Warp != "on" {
		t.Errorf("chain identity = %#v", got[2])
	}

	// Equal timestamps settle deterministically rather than depending on writer order.
	tied := ExitObservation{At: base.Add(time.Minute), Group: "US", Node: "TJ-US2", IP: "9.9.9.9", Country: "US"}
	if err := store.RecordExit(ctx, tied); err != nil {
		t.Fatal(err)
	}
	got, err = store.LatestExits(ctx)
	if err != nil || got[1].IP != "9.9.9.9" {
		t.Fatalf("deterministic timestamp tie = %#v, %v", got, err)
	}
	if err := store.RecordExit(ctx, observations[1]); err != nil {
		t.Fatal(err)
	}
	got, err = store.LatestExits(ctx)
	if err != nil || got[1].IP != "9.9.9.9" {
		t.Fatalf("timestamp tie depended on write order = %#v, %v", got, err)
	}
	// Exit storage is additive within schema version 1, so a previous daemon
	// continues writing its known tables after the new table appears.
	decision := Decision{ID: "old-daemon-compatible", At: base, Source: "test", Group: "US", Action: "kept"}
	if err := store.RecordDecision(ctx, decision); err != nil {
		t.Fatalf("legacy decision write after exit observation: %v", err)
	}
	db, _, err := store.openAnalytics(false)
	if err != nil {
		t.Fatal(err)
	}
	version, err := queryInteger(db, "PRAGMA user_version")
	closeAnalytics(db)
	if err != nil || version != 1 {
		t.Fatalf("exit table changed analytics schema version: %d, %v", version, err)
	}
}

func TestExitObservationsPreserveExactSafeRouteNames(t *testing.T) {
	t.Parallel()
	store := testStore(t, 3)
	ctx := context.Background()
	at := store.now().UTC()
	for _, observation := range []ExitObservation{
		{At: at, Group: " group ", Chain: " chain ", Node: " node ", IP: "1.1.1.1"},
		{At: at.Add(time.Second), Group: "group", Chain: "chain", Node: "node", IP: "8.8.8.8"},
	} {
		if err := store.RecordExit(ctx, observation); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.LatestExits(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("exact route observations = %#v, %v", got, err)
	}
	if got[0].Group != " group " || got[0].Chain != " chain " || got[0].Node != " node " || got[0].IP != "1.1.1.1" {
		t.Fatalf("safe spaced identity was collapsed: %#v", got[0])
	}
	for _, sensitive := range []ExitObservation{
		{At: at, Group: " https://private.example ", Node: "node", IP: "1.1.1.1"},
		{At: at, Group: "group", Node: " /Users/private/node ", IP: "1.1.1.1"},
	} {
		if err := store.RecordExit(ctx, sensitive); err == nil {
			t.Fatalf("accepted sensitive route identity: %#v", sensitive)
		}
	}
}

func TestExitObservationsRejectIncompletePrivateAndNoncanonicalRecords(t *testing.T) {
	store := testStore(t, 3)
	valid := ExitObservation{At: store.now(), Group: "US", Node: "node", IP: "1.1.1.1"}
	tests := []ExitObservation{
		{Group: valid.Group, Node: valid.Node, IP: valid.IP},
		{At: valid.At, Node: valid.Node, IP: valid.IP},
		{At: valid.At, Group: valid.Group, IP: valid.IP},
		{At: valid.At, Group: valid.Group, Node: valid.Node, IP: "10.0.0.1"},
		{At: valid.At, Group: valid.Group, Node: valid.Node, IP: "192.0.2.1"},
		{At: valid.At, Group: valid.Group, Node: valid.Node, IP: "2606:4700:4700:0:0:0:0:1111"},
		{At: valid.At, Group: valid.Group, Node: valid.Node, IP: valid.IP, Country: "USA"},
		{At: valid.At, Group: valid.Group, Node: valid.Node, IP: valid.IP, Colo: "not a colo"},
		{At: valid.At, Group: valid.Group, Node: valid.Node, IP: valid.IP, Warp: "unknown"},
		{At: valid.At, Group: "https://private.example", Node: valid.Node, IP: valid.IP},
	}
	for _, observation := range tests {
		if err := store.RecordExit(context.Background(), observation); err == nil {
			t.Errorf("accepted invalid exit observation: %#v", observation)
		}
	}
	if got, err := store.LatestExits(context.Background()); err != nil || len(got) != 0 {
		t.Fatalf("rejected observations changed journal: %#v, %v", got, err)
	}
}

func TestExitObservationReadDoesNotMigrateOlderVersionOneDatabase(t *testing.T) {
	store := testStore(t, 3)
	decision := Decision{ID: "old-writer", At: store.now(), Source: "test", Group: "g", Action: "kept"}
	if err := store.RecordDecision(context.Background(), decision); err != nil {
		t.Fatal(err)
	}
	db, _, err := store.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := execSQL(db, "DROP TABLE exit_observations"); err != nil {
		closeAnalytics(db)
		t.Fatal(err)
	}
	closeAnalytics(db)
	got, err := store.LatestExits(context.Background())
	if err != nil || got != nil {
		t.Fatalf("old database exits = %#v, %v", got, err)
	}
	db, _, err = store.openAnalytics(false)
	if err != nil {
		t.Fatal(err)
	}
	exists, err := analyticsTableExists(db, "exit_observations")
	closeAnalytics(db)
	if err != nil || exists {
		t.Fatalf("read-only lookup migrated old database: exists=%t, err=%v", exists, err)
	}
}

func TestExitObservationRetentionIsBoundedByNewestTime(t *testing.T) {
	store := testStore(t, 3)
	base := store.now().UTC()
	seed := ExitObservation{At: base, Group: "g", Node: "seed", IP: "1.1.1.1"}
	if err := store.RecordExit(context.Background(), seed); err != nil {
		t.Fatal(err)
	}
	db, _, err := store.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	err = withAnalyticsTransaction(context.Background(), db, func() error {
		for index := 0; index < exitObservationRetention+2; index++ {
			if _, err := execChanged(db, "INSERT INTO exit_observations(group_name, chain, node, at_ns, ip, country, colo, warp) VALUES(?, ?, ?, ?, ?, ?, ?, ?)",
				"retained", "", fmt.Sprintf("node-%04d", index), base.Add(time.Duration(index+1)*time.Second).UnixNano(), "1.1.1.1", "US", "", ""); err != nil {
				return err
			}
		}
		return nil
	})
	closeAnalytics(db)
	if err != nil {
		t.Fatal(err)
	}
	latest := ExitObservation{At: base.Add(time.Duration(exitObservationRetention+3) * time.Second), Group: "retained", Node: "latest", IP: "8.8.8.8"}
	if err := store.RecordExit(context.Background(), latest); err != nil {
		t.Fatal(err)
	}
	got, err := store.LatestExits(context.Background())
	if err != nil || len(got) != exitObservationRetention {
		t.Fatalf("retained exits = %d, %v", len(got), err)
	}
	foundLatest, foundOldest := false, false
	for _, observation := range got {
		foundLatest = foundLatest || observation.Node == "latest"
		foundOldest = foundOldest || observation.Node == "node-0000" || observation.Node == "seed"
	}
	if !foundLatest || foundOldest {
		t.Fatalf("retention boundary latest=%t oldest=%t", foundLatest, foundOldest)
	}
}

func TestDecisionJournalRoundTripIsIdempotentAndSeparateFromBudget(t *testing.T) {
	store := testStore(t, 3)
	if err := store.Record(context.Background(), model.Sample{Node: "a", Scope: "front", Kind: "bench", Mbps: 7}); err != nil {
		t.Fatal(err)
	}
	legacyBefore, err := os.ReadFile(store.file)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, time.November, 24, 13, 5, 0, 123, time.FixedZone("CST", 8*60*60))
	observedAt := at.UTC()
	decision := Decision{
		ID: "event-1", At: at, Source: "bench", Group: "US", Before: "a", After: "b", Action: "switched",
		Candidates: []DecisionCandidate{{
			Node: "b", Kind: "sweep", ObservedAt: &observedAt, Mbps: 12,
			ValidationOrder: 1, Validation: "passed", Selected: true,
		}},
	}
	if err := store.RecordDecision(context.Background(), decision); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordDecision(context.Background(), decision); err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	conflict := decision
	conflict.After = "c"
	if err := store.RecordDecision(context.Background(), conflict); err == nil {
		t.Fatal("accepted conflicting decision id")
	}
	got, err := store.DecisionByID(context.Background(), decision.ID)
	if err != nil {
		t.Fatal(err)
	}
	decision.At = decision.At.UTC()
	if !reflect.DeepEqual(got, decision) {
		t.Fatalf("decision = %#v, want %#v", got, decision)
	}
	recent, err := store.RecentDecisions(context.Background(), 1)
	if err != nil || len(recent) != 1 || recent[0].ID != decision.ID {
		t.Fatalf("recent = %#v, %v", recent, err)
	}
	legacyAfter, err := os.ReadFile(store.file)
	if err != nil || string(legacyBefore) != string(legacyAfter) {
		t.Fatalf("analytics changed JSON budget ledger: %v", err)
	}
	info, err := os.Stat(store.analyticsPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("analytics database mode = %v, %v", info, err)
	}
}

func TestAnalyticsPreservesExistingFilePermissions(t *testing.T) {
	store := testStore(t, 3)
	first := Decision{ID: "first", At: store.now(), Source: "test", Group: "g", Action: "kept"}
	if err := store.RecordDecision(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(store.analyticsPath(), 0o640); err != nil {
		t.Fatal(err)
	}
	second := Decision{ID: "second", At: store.now().Add(time.Second), Source: "test", Group: "g", Action: "kept"}
	if err := store.RecordDecision(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.analyticsPath())
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("existing database mode = %v, %v", info, err)
	}
}

func TestDecisionJournalRetentionKeepsNewestEvents(t *testing.T) {
	if testing.Short() {
		t.Skip("retention test performs durable sqlite transactions")
	}
	store := testStore(t, 3)
	base := store.now().UTC()
	for index := 0; index < decisionRetention+2; index++ {
		decision := Decision{ID: fmt.Sprintf("event-%04d", index), At: base.Add(time.Duration(index) * time.Second), Source: "test", Group: "g", Action: "kept"}
		if err := store.RecordDecision(context.Background(), decision); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.RecentDecisions(context.Background(), decisionRetention+10)
	if err != nil || len(got) != decisionRetention {
		t.Fatalf("retained decisions = %d, %v", len(got), err)
	}
	if got[0].ID != "event-1001" || got[len(got)-1].ID != "event-0002" {
		t.Fatalf("retention boundaries = %q .. %q", got[0].ID, got[len(got)-1].ID)
	}
	if _, err := store.DecisionByID(context.Background(), "event-0000"); !errors.Is(err, ErrDecisionNotFound) {
		t.Fatalf("old decision survived retention: %v", err)
	}
}

func TestRouteJournalBatchIdempotencyAndCalendarAggregation(t *testing.T) {
	store := testStore(t, 3)
	base := time.Date(2026, time.November, 24, 3, 10, 0, 0, time.UTC)
	batch := []RouteBucket{
		{Start: base.Add(10 * time.Second), Exit: "US", RegionSource: RouteRegionConfigured, Target: "DE", Chain: "warp", DownloadBytes: 8, Connections: 1},
		{Start: base.Add(40 * time.Minute), Exit: "US", RegionSource: RouteRegionConfigured, Target: "DE", Chain: "warp", UploadBytes: 3, Connections: 2},
		{Start: base, Exit: "", Target: "", Chain: "", DownloadBytes: 5},
	}
	if err := store.AddRouteBuckets(context.Background(), batch, "poll-1"); err != nil {
		t.Fatal(err)
	}
	replay := []RouteBucket{batch[2], batch[1], batch[0]}
	if err := store.AddRouteBuckets(context.Background(), replay, "poll-1"); err != nil {
		t.Fatalf("replayed poll: %v", err)
	}
	changed := append([]RouteBucket(nil), batch...)
	changed[0].DownloadBytes++
	if err := store.AddRouteBuckets(context.Background(), changed, "poll-1"); err == nil {
		t.Fatal("accepted reused poll id with different counters")
	}
	hourly, err := store.RouteBuckets(context.Background(), base.Truncate(time.Hour), base.Add(time.Hour), RouteHour)
	if err != nil || len(hourly) != 2 {
		t.Fatalf("hourly buckets = %#v, %v", hourly, err)
	}
	var known, unknown RouteBucket
	for _, bucket := range hourly {
		if bucket.Exit == "US" {
			known = bucket
		} else {
			unknown = bucket
		}
	}
	if known.DownloadBytes != 8 || known.UploadBytes != 3 || known.Connections != 3 || known.RegionSource != RouteRegionConfigured {
		t.Fatalf("known route = %#v", known)
	}
	if unknown.Exit != RouteUnknown || unknown.Target != RouteUnknown || unknown.Chain != RouteUnknown || unknown.DownloadBytes != 5 {
		t.Fatalf("unknown route = %#v", unknown)
	}
	period, err := store.RouteBuckets(context.Background(), base, base.Add(time.Hour), RoutePeriod)
	if err != nil || len(period) != 2 || !period[0].Start.Equal(base) || !period[1].Start.Equal(base) {
		t.Fatalf("period routes = %#v, %v", period, err)
	}
}

func TestRouteJournalKeepsDistinctPhysicalEntries(t *testing.T) {
	store := testStore(t, 3)
	start := store.now().UTC().Truncate(time.Minute)
	buckets := []RouteBucket{
		{Start: start, Entry: "JP", Exit: "US", RegionSource: RouteRegionConfigured, Target: "DE", Chain: "warp", DownloadBytes: 4},
		{Start: start, Entry: "SG", Exit: "US", RegionSource: RouteRegionConfigured, Target: "DE", Chain: "warp", DownloadBytes: 6},
	}
	if err := store.AddRouteBuckets(context.Background(), buckets, "two-entries"); err != nil {
		t.Fatal(err)
	}
	got, err := store.RouteBuckets(context.Background(), start, start.Add(time.Minute), RouteMinute)
	if err != nil || len(got) != 2 || got[0].Entry == got[1].Entry || got[0].DownloadBytes+got[1].DownloadBytes != 10 {
		t.Fatalf("entry-separated routes = %#v, %v", got, err)
	}
}

func TestRouteJournalRollsBackFailedBatchAndAllowsRetry(t *testing.T) {
	store := testStore(t, 3)
	start := store.now().UTC().Truncate(time.Minute)
	key := RouteBucket{Start: start, Exit: "US", RegionSource: RouteRegionPeer, Target: "FR", Chain: "front", DownloadBytes: math.MaxInt64}
	if err := store.AddRouteBucket(context.Background(), key, "poll-1"); err != nil {
		t.Fatal(err)
	}
	overflow := key
	overflow.DownloadBytes = 1
	if err := store.AddRouteBucket(context.Background(), overflow, "poll-2"); err == nil {
		t.Fatal("accepted overflowing route counter")
	}
	retry := key
	retry.DownloadBytes = 0
	retry.UploadBytes = 1
	if err := store.AddRouteBucket(context.Background(), retry, "poll-2"); err != nil {
		t.Fatalf("rolled-back source id could not retry: %v", err)
	}
	got, err := store.RouteBuckets(context.Background(), start, start.Add(time.Minute), RouteMinute)
	if err != nil || len(got) != 1 || got[0].DownloadBytes != math.MaxInt64 || got[0].UploadBytes != 1 {
		t.Fatalf("route after retry = %#v, %v", got, err)
	}
}

func TestRouteJournalRetentionDropsExpiredBuckets(t *testing.T) {
	store := testStore(t, 3)
	now := store.now().UTC().Truncate(time.Minute)
	buckets := []RouteBucket{
		{Start: now.Add(-routeRetention - time.Minute), Exit: "US", Target: "DE", Chain: "old", DownloadBytes: 7},
		{Start: now, Exit: "JP", Target: "US", Chain: "current", DownloadBytes: 9},
	}
	if err := store.AddRouteBuckets(context.Background(), buckets, "retention-poll"); err != nil {
		t.Fatal(err)
	}
	got, err := store.RouteBuckets(context.Background(), time.Time{}, time.Time{}, RouteMinute)
	if err != nil || len(got) != 1 || got[0].Chain != "current" || got[0].DownloadBytes != 9 {
		t.Fatalf("retained routes = %#v, %v", got, err)
	}
}

func TestRouteJournalConcurrentWritersPreserveEveryDelta(t *testing.T) {
	store := testStore(t, 3)
	start := store.now().UTC().Truncate(time.Minute)
	const writers = 16
	var wg sync.WaitGroup
	for index := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bucket := RouteBucket{Start: start, Exit: "JP", RegionSource: RouteRegionPeer, Target: "US", Chain: "primary", DownloadBytes: 1, Connections: 1}
			if err := store.AddRouteBucket(context.Background(), bucket, "poll-"+string(rune('a'+index))); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := store.RouteBuckets(context.Background(), start, start.Add(time.Minute), RouteMinute)
	if err != nil || len(got) != 1 || got[0].DownloadBytes != writers || got[0].Connections != writers {
		t.Fatalf("concurrent route = %#v, %v", got, err)
	}
}

func TestAnalyticsRejectsCorruptDatabaseAndCancelledWrites(t *testing.T) {
	store := testStore(t, 3)
	if err := store.ensureDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.analyticsPath(), []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecentDecisions(context.Background(), 10); err == nil {
		t.Fatal("corrupt analytics database was accepted")
	}
	if err := os.Remove(store.analyticsPath()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	decision := Decision{ID: "cancelled", At: time.Now(), Source: "test", Group: "g", Action: "kept"}
	if err := store.RecordDecision(ctx, decision); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write error = %v", err)
	}
	if _, err := os.Stat(store.analyticsPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled write created database: %v", err)
	}
}

func TestAnalyticsRejectsUnknownSchemaVersion(t *testing.T) {
	store := testStore(t, 3)
	decision := Decision{ID: "known", At: store.now(), Source: "test", Group: "g", Action: "kept"}
	if err := store.RecordDecision(context.Background(), decision); err != nil {
		t.Fatal(err)
	}
	db, _, err := store.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := execSQL(db, "PRAGMA user_version = 99"); err != nil {
		closeAnalytics(db)
		t.Fatal(err)
	}
	closeAnalytics(db)
	decision.ID = "rejected"
	if err := store.RecordDecision(context.Background(), decision); err == nil {
		t.Fatal("write accepted an unknown analytics schema")
	}
	if _, err := store.RecentDecisions(context.Background(), 10); err == nil {
		t.Fatal("read accepted an unknown analytics schema")
	}
}

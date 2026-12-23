//go:build cgo

package history

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLatestTracePeerDoesNotFollowPreviousSameIPGoogleCheck(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	at := store.now()
	first := ExitObservation{At: at, Group: "main", Node: "A", IP: "1.1.1.1", EntryIP: "9.9.9.9",
		Google: &GoogleRegionObservation{At: at.Add(time.Second), Status: GoogleRegionObserved, Country: "US"}}
	for i, peer := range []string{first.EntryIP, "8.8.8.8", ""} {
		o := first
		if i > 0 {
			o.Google = nil
			o.At = at.Add(time.Duration(i) * time.Minute)
			o.EntryIP = peer
		}
		if err := store.RecordExit(ctx, o); err != nil {
			t.Fatal(err)
		}
		rows, err := store.LatestExits(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		if err := store.LoadTraceEntries(ctx, rows); err != nil || rows[0].EntryIP != peer || rows[0].Google == nil {
			t.Fatalf("round %d failed exact lookup: %+v %v", i, rows, err)
		}
	}
}

func TestGoogleRegionObservationAttachesToExactExit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := testStore(t, 3)
	base := time.Date(2026, time.December, 16, 7, 0, 0, 0, time.UTC)
	regionAt := base.Add(3 * time.Second)
	direct := ExitObservation{At: base, Group: "US", Node: "candidate", IP: "1.1.1.1", Country: "US"}
	chain := direct
	chain.Chain = "US-WARP"

	record := func(observation ExitObservation) {
		t.Helper()
		if err := store.RecordExit(ctx, observation); err != nil {
			t.Fatal(err)
		}
	}
	latest := func() []ExitObservation {
		t.Helper()
		rows, err := store.LatestExits(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	// A v0.7.3 database has the exit table and no Google region table.
	db, _, err := store.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = execChanged(db, "INSERT INTO exit_observations(group_name, chain, node, at_ns, ip, country, colo, warp) VALUES(?, ?, ?, ?, ?, ?, ?, ?)",
		direct.Group, direct.Chain, direct.Node, direct.At.UnixNano(), direct.IP, direct.Country, direct.Colo, direct.Warp)
	if err != nil {
		closeAnalytics(db)
		t.Fatal(err)
	}
	if rows := latest(); len(rows) != 1 || rows[0].Google != nil {
		closeAnalytics(db)
		t.Fatalf("legacy exit = %#v", rows)
	}
	hasGoogle, err := analyticsTableExists(db, "google_region_observations")
	closeAnalytics(db)
	if err != nil || hasGoogle {
		t.Fatalf("legacy read created Google schema: exists=%t, err=%v", hasGoogle, err)
	}

	paired := direct
	paired.At = base.Add(time.Second)
	paired.Google = &GoogleRegionObservation{At: regionAt, Country: "cn", Status: GoogleRegionObserved}
	// The manual action gets the trace first, the daemon commits a fresher
	// trace through the same public IP, and the manual Google query finishes.
	direct.At = base.Add(2 * time.Second)
	direct.Colo = "SJC"
	record(direct)
	record(paired)
	if rows := latest(); len(rows) != 1 || !rows[0].At.Equal(direct.At) || rows[0].Colo != "SJC" ||
		rows[0].Google == nil || !rows[0].Google.At.Equal(regionAt) {
		t.Fatalf("same-IP interleave lost a fresh observation: %#v", rows)
	}
	record(chain)
	direct.At = base.Add(time.Minute)
	direct.Colo = "LAX"
	record(direct)
	rows := latest()
	if len(rows) != 2 || rows[0].Country != "US" || rows[0].Colo != "LAX" ||
		rows[0].Google == nil || rows[0].Google.Country != "CN" || !rows[0].Google.At.Equal(regionAt) ||
		rows[1].Google != nil {
		t.Fatalf("independent direct and chain evidence = %#v", rows)
	}

	// The old writer can refresh Cloudflare or rotate the address using its
	// original columns. Returning to a retired address cannot revive evidence.
	db, _, err = store.openAnalytics(true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAnalytics(db)
	legacyRefresh := func(ip string, at time.Time) {
		t.Helper()
		if changed, err := execChanged(db, "UPDATE exit_observations SET at_ns=?, ip=? WHERE group_name=? AND chain=? AND node=?",
			at.UnixNano(), ip, direct.Group, direct.Chain, direct.Node); err != nil || !changed {
			t.Fatalf("legacy refresh changed=%t, err=%v", changed, err)
		}
	}
	legacyRefresh("1.1.1.1", base.Add(2*time.Minute))
	if google := latest()[0].Google; google == nil || !google.At.Equal(regionAt) {
		t.Fatalf("legacy refresh dropped same-address reading: %#v", google)
	}
	legacyRefresh("8.8.8.8", base.Add(3*time.Minute))
	if google := latest()[0].Google; google != nil {
		t.Fatalf("reading carried over to a different address: %#v", google)
	}
	legacyRefresh("1.1.1.1", base.Add(4*time.Minute))
	if err := store.RecordExit(ctx, paired); !errors.Is(err, ErrGoogleRegionSuperseded) {
		t.Fatalf("late reading from an earlier IP period: %v", err)
	}
	if google := latest()[0].Google; google != nil {
		t.Fatalf("stale retry revived a reading for a retired address: %#v", google)
	}
	version, err := queryInteger(db, "PRAGMA user_version")
	if err != nil || version != 1 {
		t.Fatalf("analytics schema version = %d, %v", version, err)
	}
}

func TestGoogleRegionObservationFreshnessAndConflicts(t *testing.T) {
	t.Parallel()
	store := testStore(t, 3)
	ctx := context.Background()
	base := time.Date(2026, time.December, 16, 7, 0, 0, 0, time.UTC)
	observation := ExitObservation{At: base, Group: "SG", Node: "candidate", IP: "1.1.1.1"}
	for _, step := range []struct {
		name        string
		reading     GoogleRegionObservation
		wantCountry string
		wantReason  string
		wantErr     error
	}{
		{"initial", GoogleRegionObservation{At: base, Status: GoogleRegionObserved, Country: "SG"}, "SG", "", nil},
		{"idempotent retry", GoogleRegionObservation{At: base, Status: GoogleRegionObserved, Country: "SG"}, "SG", "", nil},
		{"same-time unknown", GoogleRegionObservation{At: base, Status: GoogleRegionUnknown, Reason: "timeout"}, "SG", "", ErrGoogleRegionSuperseded},
		{"same-time conflicting country", GoogleRegionObservation{At: base, Status: GoogleRegionObserved, Country: "CN"}, "SG", "", ErrGoogleRegionSuperseded},
		{"newer unknown", GoogleRegionObservation{At: base.Add(time.Minute), Status: GoogleRegionUnknown}, "", "", nil},
		{"same-time reason", GoogleRegionObservation{At: base.Add(time.Minute), Status: GoogleRegionUnknown, Reason: "route"}, "", "route", nil},
		{"same-time conflicting reason", GoogleRegionObservation{At: base.Add(time.Minute), Status: GoogleRegionUnknown, Reason: "http"}, "", "route", ErrGoogleRegionSuperseded},
		{"older retry", GoogleRegionObservation{At: base, Status: GoogleRegionObserved, Country: "US"}, "", "route", ErrGoogleRegionSuperseded},
		{"restored observability", GoogleRegionObservation{At: base.Add(2 * time.Minute), Status: GoogleRegionObserved, Country: "SG"}, "SG", "", nil},
		{"newer equivalent exists", GoogleRegionObservation{At: base, Status: GoogleRegionObserved, Country: "SG"}, "SG", "", nil},
	} {
		observation.Google = &step.reading
		if err := store.RecordExit(ctx, observation); !errors.Is(err, step.wantErr) {
			t.Fatalf("%s: record error = %v, want %v", step.name, err, step.wantErr)
		}
		rows, err := store.LatestExits(ctx)
		if err != nil || len(rows) != 1 || rows[0].Google == nil || rows[0].Google.Country != step.wantCountry || rows[0].Google.Reason != step.wantReason {
			t.Fatalf("%s: rows=%#v, err=%v", step.name, rows, err)
		}
		if google := rows[0].Google; (google.Status == GoogleRegionObserved) != (google.Country != "") {
			t.Fatalf("%s: inconsistent status and country: %#v", step.name, google)
		}
	}
	for _, invalid := range []GoogleRegionObservation{
		{Status: GoogleRegionUnknown},
		{At: base, Status: "blocked", Country: "CN"},
		{At: base, Status: GoogleRegionUnknown, Country: "IR"},
		{At: base, Status: GoogleRegionObserved},
		{At: base, Status: GoogleRegionObserved, Country: "USA"},
		{At: base, Status: GoogleRegionObserved, Country: "SG", Reason: "timeout"},
		{At: base, Status: GoogleRegionUnknown, Reason: "unexpected diagnostic details"},
	} {
		observation.Google = &invalid
		if err := store.RecordExit(ctx, observation); err == nil {
			t.Errorf("accepted invalid Google region observation %#v", invalid)
		}
	}
}

//go:build cgo

package history

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMatchDetailsStayWithinOneRouteAndOneWeek(t *testing.T) {
	s := testStore(t, 3)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	s.now = func() time.Time { return now }
	at := now.Add(-time.Hour)
	b := RouteBucket{Start: at, Chain: "fallback → SG1", Entry: "SG", Target: "NL", DownloadBytes: 81, UploadBytes: 12, Connections: 3}
	row := MatchDelta{Start: at, RouteKey: b.MatchKey(), MatchPeer: MatchPeer{Destination: "test.example:443", Resolved: "1.1.1.1:443", Application: "Example", Process: "Helper", Network: "TCP"}, DownloadBytes: 20, UploadBytes: 2, Connections: 1}
	other := row
	other.Destination = "[2606:4700:4700::1111]:443"
	other.Resolved = ""
	other.DownloadBytes = 12
	if err := s.AddRoutePoll(ctx, []RouteBucket{b}, []MatchDelta{row, other}, "batch"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRoutePoll(ctx, []RouteBucket{b}, []MatchDelta{other, row}, "batch"); err != nil {
		t.Fatalf("safe replay: %v", err)
	}
	if err := s.AddRoutePoll(ctx, []RouteBucket{b}, []MatchDelta{other}, "batch"); err == nil {
		t.Fatal("same token with different attribution")
	}
	extra := b
	extra.Start = at.Add(10 * time.Second)
	extra.UploadBytes, extra.DownloadBytes, extra.Connections = 0, 7, 0
	more := row
	more.Start = extra.Start
	more.UploadBytes, more.DownloadBytes, more.Connections = 0, 7, 0
	if err := s.AddRoutePoll(ctx, []RouteBucket{extra}, []MatchDelta{more}, "extra"); err != nil {
		t.Fatal(err)
	}
	wrong := b
	wrong.Target = "DE"
	wrongRow := row
	wrongRow.RouteKey = wrong.MatchKey()
	if err := s.AddRoutePoll(ctx, []RouteBucket{wrong}, []MatchDelta{wrongRow}, "de"); err != nil {
		t.Fatal(err)
	}
	fetch := func(key string, since, until time.Time, offset int) MatchPage {
		t.Helper()
		page, err := s.MatchHistory(ctx, key, since, until, offset, 1)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := fetch(b.MatchKey(), at, now, 0)
	if page.Total != 2 || len(page.Items) != 1 || page.Items[0].Destination != row.Destination || page.Items[0].DownloadBytes != 27 || page.Items[0].Connections != 1 || page.DownloadBytes != 39 || page.UploadBytes != 4 || page.Connections != 2 || !page.Items[0].Last.Equal(at) {
		t.Fatalf("detail aggregation: %+v", page)
	}
	if next := fetch(b.MatchKey(), at, now, 1); next.Total != 2 || len(next.Items) != 1 || next.Items[0].Destination != other.Destination {
		t.Fatalf("next: %+v", next)
	}
	if got := fetch(b.MatchKey(), at.Add(-time.Hour), at, 0); got.Total != 0 {
		t.Fatalf("end was inclusive: %+v", got)
	}
	for _, k := range []RouteBucket{
		{Entry: "JP", Target: "NL", Chain: b.Chain},
		{Entry: "SG", Target: "NL", Chain: "other"},
		{Entry: "SG", Exit: "US", RegionSource: RouteRegionConfigured, Target: "NL", Chain: b.Chain},
	} {
		if got := fetch(k.MatchKey(), at, now, 0); got.Total != 0 {
			t.Fatalf("mixed route %v: %+v", k, got)
		}
	}
	now = at.Add(7*24*time.Hour + time.Second)
	if got := fetch(b.MatchKey(), at.Add(-time.Hour), now, 0); got.Total != 0 {
		t.Fatal("expired details visible before cleanup")
	}
	if err := s.PruneMatchHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if contents, err := os.ReadFile(s.analyticsPath()); err != nil || bytes.Contains(contents, []byte("test.example")) {
		t.Fatalf("expired data retained: %v", err)
	}
	buckets, err := s.RouteBuckets(ctx, at, now, RoutePeriod)
	if err != nil || len(buckets) != 2 {
		t.Fatalf("expected both regional rows: %v %v", buckets, err)
	}
	for _, v := range buckets {
		if v.Target == "NL" && (v.Connections != 3 || v.DownloadBytes != 88) {
			t.Fatalf("changed totals: %+v", v)
		}
	}
}

func TestMatchHistoryMissingLegacyAndAtomicFailure(t *testing.T) {
	ctx := context.Background()
	s := New(filepath.Join(t.TempDir(), "absent", "records.json"), 3, 1)
	now := time.Now().UTC()
	b := RouteBucket{Start: now.Add(-time.Hour), Chain: "abc", Target: "NL", Connections: 1}
	read := func() {
		t.Helper()
		got, err := s.MatchHistory(ctx, b.MatchKey(), now.Add(-time.Hour*3), now, 0, 5)
		if err != nil || got.Total != 0 {
			t.Fatalf("unexpected history %+v: %v", got, err)
		}
	}
	read()
	if err := s.PruneMatchHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.analyticsPath()); !os.IsNotExist(err) {
		t.Fatal("created analytics on an empty read or prune")
	}
	if err := s.AddRouteBucket(ctx, b, "old"); err != nil {
		t.Fatal(err)
	}
	read()
	bad := MatchDelta{Start: b.Start, RouteKey: b.MatchKey(), MatchPeer: MatchPeer{Destination: "secret.example:443"}, Connections: 2}
	if err := s.AddRoutePoll(ctx, []RouteBucket{b}, []MatchDelta{bad}, "bad"); err == nil {
		t.Fatal("accepted more matches than the parent")
	}
	read()
	normal, err := s.RouteBuckets(ctx, b.Start.Add(-time.Minute), now, RoutePeriod)
	if err != nil || len(normal) != 1 || normal[0].Connections != 1 {
		t.Fatalf("non-atomic: %+v %v", normal, err)
	}
}

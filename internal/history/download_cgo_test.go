//go:build cgo

package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

func TestDownloadEntriesOnlyJoinExactSuccessfulSamples(t *testing.T) {
	ctx := t.Context()
	store := New(filepath.Join(t.TempDir(), "history.json"), 10, 1)
	sample := model.Sample{
		At: time.Now().UTC(), Node: "n", Provider: "provider", Scope: "front", Kind: "bench", Mbps: 42,
		Profile:  model.DownloadProfile{Streams: 3, TotalBytes: 300, Target: strings.Repeat("a", 64)},
		EntryIPs: [model.MaxDownloadStreams]string{"1.1.1.1", "1.1.1.1", "2606:4700:4700::1111"},
	}
	if err := store.Record(ctx, sample); err != nil {
		t.Fatal(err)
	}
	ledger, err := os.ReadFile(store.file)
	if err != nil || strings.Contains(string(ledger), "1.1.1.1") || strings.Contains(string(ledger), "EntryIP") {
		t.Fatalf("peer leaked to budget ledger: %s %v", ledger, err)
	}
	snap, err := store.ReadOnlySnapshot()
	if err != nil || len(snap.Samples) != 1 {
		t.Fatal(snap, err)
	}
	if err := store.LoadDownloadEntries(ctx, snap.Samples); err != nil || snap.Samples[0].EntryIPs[0] != "" {
		t.Fatal("missing analytics must leave the peer unknown", err)
	}
	if err := store.RecordDownloadEntries(ctx, sample); err != nil {
		t.Fatal(err)
	}
	rows := snap.Samples
	for range 8 {
		rows = append(rows, sample)
	}
	rows[1].At = sample.At.Add(time.Nanosecond)
	rows[2].Kind = "quick"
	rows[3].Provider = "other"
	rows[4].Node = "other"
	rows[5].Profile.Target = strings.Repeat("b", 64)
	rows[6].Profile.TotalBytes++
	rows[7].Scope = "chain:n"
	rows[8].Failures = 1
	if err := store.LoadDownloadEntries(ctx, rows); err != nil || rows[0].EntryIPs != sample.EntryIPs {
		t.Fatalf("read multi-stream download: %v %v", rows[0], err)
	}
	for _, row := range rows[1:] {
		if row.EntryIPs[0] != "" {
			t.Fatalf("misattribution: %+v", row)
		}
	}
	for _, bad := range []string{"", "127.0.0.1", "peer.example", "192.0.2.1", "fe80::1%en0"} {
		invalid := sample
		invalid.EntryIPs[1] = bad
		if store.RecordDownloadEntries(ctx, invalid) == nil {
			t.Fatalf("accepted invalid peer %q", bad)
		}
	}
	store.now = func() time.Time { return sample.At.Add(ScoreRetention + time.Second) }
	if err := store.LoadDownloadEntries(ctx, rows); err != nil || rows[0].EntryIPs[0] != "" {
		t.Fatal("expired entry still visible", err)
	}
}

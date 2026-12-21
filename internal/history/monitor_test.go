package history

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMonitorReadOnlyLivenessAndLastValid(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := New(filepath.Join(dir, "ledger.json"), 50, 1)
	if running, err := s.DaemonRunning(); err != nil || running {
		t.Fatal(running, err)
	}
	if rows, err := s.JobStatuses(); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if err := s.WithLock(ctx, "daemon", func() error {
		running, err := s.DaemonRunning()
		if err != nil || !running {
			t.Fatal(running, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if running, err := s.DaemonRunning(); err != nil || running {
		t.Fatal("stale lock", running, err)
	}
	first := time.Now().UTC()
	job := JobStatus{Kind: "google", Group: "US", At: first, State: "mismatch", Country: "CN"}
	if err := s.RecordJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	job.State = "budget"
	job.Country = ""
	job.At = first.Add(time.Minute)
	if err := s.RecordJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	job.State = "ok"
	job.At = first.Add(-time.Minute)
	if err := s.RecordJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	rows, err := s.JobStatuses()
	if got := rows[job.Key()]; err != nil || got.State != "budget" || !got.LastValid.Equal(first) {
		t.Fatal(got, err)
	}
}

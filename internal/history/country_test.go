package history

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCountryTransitionsSurviveRestartAndRetryFailedDelivery(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.json")
	var undo []func() error
	var accepted []bool
	step := 0
	observe := func(level string, accept bool, expected int) {
		t.Helper()
		step++
		store := New(file, 10, 1) // each call simulates a separate daemon/CLI
		err := store.CountryTransition(context.Background(), "pool", level, time.Unix(int64(step), 0), func(recovered bool, retry func() error) bool {
			if recovered != (level == "") {
				t.Fatal("wrong notification type")
			}
			if !accept {
				return false
			}
			accepted = append(accepted, recovered)
			undo = append(undo, retry)
			return true
		})
		if err != nil || len(accepted) != expected {
			t.Fatalf("step %d, accepted %v, error %v", step, accepted, err)
		}
	}
	observe("", true, 0)
	observe("unknown", false, 0)
	observe("unknown", true, 1)
	observe("unknown", true, 1)
	if err := undo[0](); err != nil {
		t.Fatal(err)
	}
	observe("unknown", true, 2)
	observe("mismatch", true, 3)
	if err := undo[1](); err != nil {
		t.Fatal(err)
	} // stale failure
	observe("unknown", true, 3)
	observe("mismatch", true, 3)
	observe("", true, 4)
	if err := undo[3](); err != nil {
		t.Fatal(err)
	}
	observe("", true, 5)
	observe("", true, 5)
	observe("mismatch", true, 6)
}

func TestCountryEvidenceRejectsOldWatchAndKeepsPathsSeparate(t *testing.T) {
	ctx := context.Background()
	store := New(filepath.Join(t.TempDir(), "history.json"), 10, 1)
	for i, row := range []struct{ chain, node, code string }{{"exit", "a", "CN"}, {"", "a", "SG"}, {"", "b", "US"}} {
		seen := CountryWatch{Node: row.node, Expected: "SG", Google: GoogleRegionObservation{
			Status: GoogleRegionObserved, At: time.Now().Add(-time.Duration(i) * time.Minute), Country: row.code}}
		if err := store.RecordCountryWatch(ctx, "front", row.chain, seen); err != nil {
			t.Fatal(err)
		}
	}
	w, err := store.CountryWatches()
	if err != nil || len(w) != 2 || w[CountryWatchKey("front", "")].Google.Country != "SG" || w[CountryWatchKey("front", "exit")].Google.Country != "CN" {
		t.Fatalf("watches %#v: %v", w, err)
	}
}

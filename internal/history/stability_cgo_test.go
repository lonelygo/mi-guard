//go:build cgo

package history

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleRecoveryClaimAcrossManualAndScheduledProbes(t *testing.T) {
	store := testStore(t, 2)
	ctx := context.Background()
	loss := store.now().Add(-time.Hour)
	// Initialize the history as a real, already recorded loss would.
	if err := store.RecordStability(ctx, StabilityEvent{
		Group: "Stable", Node: "node", Kind: StabilityIdle, At: loss, End: loss.Add(time.Minute),
		Outcome: "closed", Target: "a.example", RequestedMS: 75000, IdleMS: 50000,
	}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var total atomic.Int32
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claimed, err := store.ClaimStabilityRecovery(ctx, "idle-test", loss)
			if err != nil {
				t.Error(err)
			}
			if claimed {
				total.Add(1)
			}
		}()
	}
	wg.Wait()
	if total.Load() != 1 {
		t.Fatalf("claims %d", total.Load())
	}
	if claimed, err := store.ClaimStabilityRecovery(ctx, "idle-test", loss.Add(time.Minute)); err != nil || !claimed {
		t.Fatal("new incident", err)
	}
}

func TestStabilityRetryAttributionAndRetention(t *testing.T) {
	ctx := context.Background()
	s := testStore(t, 2)
	now := s.now()
	from := now.Add(-time.Hour)
	load := func() []StabilityEvent {
		t.Helper()
		rows, err := s.Stability(ctx, now.Add(-100*24*time.Hour), now)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if len(load()) != 0 {
		t.Fatal("unexpected events")
	}
	if _, err := os.Stat(s.analyticsPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created db")
	}
	first := StabilityEvent{Kind: StabilityApp, At: from, End: from.Add(time.Minute), Group: "US", Node: "n1", Attempts: 1, Errors: map[string]int{"eof": 1}}
	save := func(row StabilityEvent) {
		t.Helper()
		if err := s.RecordStability(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	save(first)
	other := first
	other.Sequence = 1
	save(other)
	merged := first
	merged.Group, merged.Node = "", ""
	merged.Attempts, merged.Errors = 2, map[string]int{"eof": 1, "reset": 1}
	merged.End = merged.End.Add(time.Minute)
	save(merged)
	save(first)
	old := first
	old.At, old.End = now.Add(-ScoreRetention-time.Minute), now.Add(-ScoreRetention)
	save(old)
	rows := load()
	if len(rows) != 2 || rows[1].Node != "" || rows[1].Attempts != 2 || rows[0].Node != "n1" {
		t.Fatal(rows)
	}
	if got, err := s.Stability(ctx, now.Add(-2*time.Hour), from); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	trace := from.Add(-time.Minute)
	idle := StabilityEvent{Kind: StabilityIdle, At: from, End: from.Add(50 * time.Second), Group: "US", Node: "node", IP: "1.1.1.1", TraceAt: &trace, RequestedMS: 75000, IdleMS: 50000, Target: "example.org", Outcome: "closed"}
	save(idle)
	got, err := s.StabilityProbes(ctx, from, now)
	if err != nil || len(got) != 1 || got[0].Kind != "idle" {
		t.Fatal(got, err)
	}
	if len(load()) != 3 {
		t.Fatal(load())
	}
	for _, bad := range []func(*StabilityEvent){
		func(x *StabilityEvent) { x.RoundID = "not a complete round" },
		func(x *StabilityEvent) { x.EntryIP = "192.168.0.1" },
		func(x *StabilityEvent) { x.EntryCountry = "US" },
		func(x *StabilityEvent) { x.TraceCountry = "content" },
		func(x *StabilityEvent) { x.Target = "user:secret@example.org" },
		func(x *StabilityEvent) { x.Outcome = "sensitive payload" },
		func(x *StabilityEvent) { x.TraceAt = nil },
		func(x *StabilityEvent) { x.Errors = map[string]int{"secret": 1} },
	} {
		row := idle
		bad(&row)
		if err := s.RecordStability(ctx, row); err == nil {
			t.Fatal("unvalidated event stored")
		}
	}
}

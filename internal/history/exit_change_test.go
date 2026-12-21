//go:build cgo

package history

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestExitAddressJournal(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "guard.json")
	store := New(file, 10, 1)
	now := time.Now().UTC().Truncate(time.Second)
	store.now = func() time.Time { return now }
	write := func(group, chain, node, ip string, at time.Time) {
		t.Helper()
		o := ExitObservation{At: at, Group: group, Chain: chain, Node: node, IP: ip, Country: "US", Colo: "IAD"}
		if err := store.RecordExitFrom(ctx, o, ScoreSurvey); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range []string{"a", "b", "c", "d"} {
		write("direct", "", node, "1.1.1.1", now.Add(-time.Hour))
	}
	write("direct", "", "new", "8.8.8.8", now)
	write("front", "tunnel", "a", "8.8.4.4", now)
	write("front", "", "a", "1.1.1.1", now.Add(-time.Minute))
	if got, err := store.ExitChanges(ctx, ""); err != nil || len(got) != 0 {
		t.Fatal("first readings must not notify", got, err)
	}
	for i, node := range []string{"a", "b", "c", "d"} {
		now = now.Add(time.Duration(i+1) * time.Second)
		write("direct", "", node, "8.8.8.8", now)
		write("front", "", node, "8.8.8.8", now.Add(time.Millisecond))
		write("direct", "", node, "1.1.1.1", now.Add(-time.Second))
	}
	got, err := store.ExitChanges(ctx, "")
	if err != nil || len(got) != 1 || len(got[0].Members) != 4 || got[0].Before != "1.1.1.1" || got[0].After != "8.8.8.8" {
		t.Fatalf("grouped event %+v err=%v", got, err)
	}
	id := got[0].ID
	if got, err = store.DueExitChanges(ctx); err != nil || len(got) != 0 {
		t.Fatal("batch still open", got, err)
	}
	now = now.Add(2 * time.Minute)
	if got, err = store.DueExitChanges(ctx); err != nil || len(got) != 1 || got[0].ID != id {
		t.Fatal("batch lost", got, err)
	}
	for i := 0; i < 2; i++ {
		ok, err := store.ClaimExitChange(ctx, id)
		if err != nil || ok != (i == 0) {
			t.Fatalf("claim %d: %v %v", i, ok, err)
		}
	}
	store = New(file, 10, 1)
	store.now = func() time.Time { return now }
	if got, err = store.DueExitChanges(ctx); err != nil || len(got) != 0 {
		t.Fatal("duplicate after restart", got, err)
	}
	if err = store.RetryExitChange(ctx, id); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Minute)
	if got, err = store.DueExitChanges(ctx); err != nil || len(got) != 1 {
		t.Fatal("failed delivery lost", got, err)
	}
	write("front", "tunnel", "a", "9.9.9.9", now)
	if got, err = store.ExitChanges(ctx, ""); err != nil || len(got) != 2 || got[0].Chain != "tunnel" || got[0].Before != "8.8.4.4" {
		t.Fatal("chain mixed with front", got, err)
	}
	if got, err = store.ExitChanges(ctx, id); err != nil || len(got) != 1 || got[0].ID != id {
		t.Fatal("deep link", got, err)
	}
	now = now.Add(94 * 24 * time.Hour)
	if got, err = store.ExitChanges(ctx, ""); err != nil || len(got) != 0 {
		t.Fatal("expired", got, err)
	}
}

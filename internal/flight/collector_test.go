//go:build cgo

package flight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

type controlledSource struct {
	polls   chan struct{}
	replies chan []mihomo.TrafficConnection
}

func (s controlledSource) ActiveTraffic(ctx context.Context) (mihomo.TrafficSnapshot, error) {
	select {
	case s.polls <- struct{}{}:
	case <-ctx.Done():
		return mihomo.TrafficSnapshot{}, ctx.Err()
	}
	select {
	case reply := <-s.replies:
		if reply == nil {
			return mihomo.TrafficSnapshot{}, errors.New("offline")
		}
		return mihomo.TrafficSnapshot{Connections: reply}, nil
	case <-ctx.Done():
		return mihomo.TrafficSnapshot{}, ctx.Err()
	}
}

func TestCollectorToOfflineMap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	src := controlledSource{make(chan struct{}), make(chan []mihomo.TrafficConnection)}
	m := New(config.Config{}, src)
	dir := t.TempDir()
	store := history.New(filepath.Join(dir, "old.json"), 50, 1)
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); m.collect(ctx, store, slog.Default(), ticks) }()
	t.Cleanup(func() { cancel(); <-done; m.Close() })
	start := time.Now().Add(-time.Hour)
	step := func(data []mihomo.TrafficConnection) {
		t.Helper()
		select {
		case <-src.polls:
		case <-ctx.Done():
			t.Fatal("collector did not request next snapshot")
		}
		src.replies <- data
		select {
		case ticks <- time.Now():
		case <-ctx.Done():
			t.Fatal("collector did not settle poll")
		}
	}
	active := func(n int64) []mihomo.TrafficConnection {
		c := mihomo.TrafficConnection{ID: "live-only-id", Start: start, Chains: []string{"node"}, Download: n}
		c.Metadata.Host, c.Metadata.Process = "live-only.example", "live-only-process"
		return []mihomo.TrafficConnection{c}
	}
	step(active(1000))
	step(active(1042))
	step(nil)
	step(active(2000))
	step([]mihomo.TrafficConnection{})
	cancel()
	<-done
	rows, err := m.routeHistory(context.Background(), store, time.Now().Add(time.Second))
	if err != nil || len(rows) != 1 || rows[0].DownloadBytes != 42 || rows[0].Connections != 0 {
		t.Fatalf("persisted chart after a gap and close: %+v, %v", rows, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		content, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil || bytes.Contains(content, []byte("live-only")) {
			t.Fatalf("unexpected connection detail or unreadable file %s: %v", file.Name(), err)
		}
	}
}

func TestPinnedMatchLookupSurvivesDisconnectWithoutLeakingIntoFrames(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "records.json")
	store := history.New(path, 50, 1)
	m := New(config.Config{FlightMap: config.FlightMap{RecordHistory: true, RecordMatchDetails: true}}, unavailable{})
	defer m.Close()
	now := time.Now()
	raw := make([]mihomo.TrafficConnection, 2)
	for i, rule := range []string{"Match", "DomainSuffix"} {
		c := &raw[i]
		c.Rule, c.ID, c.Chains, c.Download, c.Start = rule, rule, []string{"SG1", "fallback"}, 100, now.Add(-time.Second)
		c.Metadata.Host, c.Metadata.Process, c.Metadata.TargetCountries = rule+".example", "local-helper", []string{"NL"}
	}
	rows, details := m.pollDeltas(snapshot{}, m.project(raw, false), now.Add(-pollInterval), now, raw)
	if err := store.AddRoutePoll(ctx, rows, details, "observed"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := m.Display(ctx, store, &out, false, false); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte(".example")) || bytes.Contains(out.Bytes(), []byte("local-helper")) {
		t.Fatal("regional frame exposed destination metadata")
	}
	var f Frame
	if err := json.Unmarshal(out.Bytes(), &f); err != nil || len(f.Buckets) != 1 || f.Online || f.Buckets[0].Connections != 2 {
		t.Fatalf("bad offline frame: %+v, %v", f, err)
	}
	got, err := store.MatchHistory(ctx, f.Buckets[0].MatchKey, now.Add(-time.Hour), now.Add(time.Minute), 0, 4)
	if err != nil || got.Total != 1 || got.Items[0].Destination != "Match.example" || got.DownloadBytes != 100 {
		t.Fatalf("bad offline details: %+v, %v", got, err)
	}
	data, err := os.ReadFile(path + ".analytics.sqlite3")
	if err != nil || bytes.Contains(data, []byte("DomainSuffix.example")) {
		t.Fatalf("explicit target was persisted: %v", err)
	}
}

package main

import (
	"context"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

func TestMonitorShowsOnlyScheduledStabilityAndActualAffinity(t *testing.T) {
	cfg := config.Config{Groups: []config.Group{
		{Name: "US", Mode: config.GroupModeSelector, IPAffinity: "Stable"},
		{Name: "Stable", Mode: config.GroupModeSelector, IPAffinity: "current"},
	}, LongConnection: config.LongConnection{Interval: 12 * time.Hour, Groups: []string{"Stable"}},
		Selection: config.Selection{IPAffinityMaxAge: 30 * time.Minute}}
	groups := dashboardGroups(cfg, nil, nil)
	if len(groups) != 2 || groups[0].IPAffinity != "Stable" || groups[1].IPAffinity != "Stable" || groups[1].IPAffinityMaxAgeSeconds != 1800 {
		t.Fatal(groups)
	}
	m := dashboardMonitor(cfg, history.New(t.TempDir()+"/h", 5, 1), history.Snapshot{}, time.Now(), groups)
	count := 0
	for _, j := range m.Jobs {
		if j.Kind == "stability" {
			if j.Group != "Stable" {
				t.Fatal(j)
			}
			count++
		}
	}
	if count != 1 {
		t.Fatal(m.Jobs)
	}
}

func TestMonitorShowsLiveHeartbeatWhileBudgetBlocksGoogle(t *testing.T) {
	now := time.Now().UTC()
	cfg := config.Config{Groups: []config.Group{{Name: "US", Mode: "selector", GoogleCountry: "US"}},
		Speed:    config.Speed{MonthlyBytes: 6 << 30, SweepBytes: 4 << 20, QuickBytes: 1 << 20},
		Schedule: config.Schedule{HeartbeatInterval: 30 * time.Second, FullInterval: 12 * time.Hour, ActiveInterval: 2 * time.Hour}}
	past := history.Snapshot{UsedBytes: (6 << 30) - 1040875, LastSweep: now.Add(-time.Hour), Heartbeats: []history.HeartbeatAggregate{{Scope: "US", LastAt: now}}}
	s := history.New(t.TempDir()+"/h", 5, 1)
	ctx := context.Background()
	if err := s.RecordJob(ctx, history.JobStatus{Kind: "google", Group: "US", State: "budget", At: now, Next: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.WithLock(ctx, "daemon", func() error {
		m := dashboardMonitor(cfg, s, past, now, nil)
		if m.Running == nil || !*m.Running || len(m.Jobs) != 4 || m.Jobs[0].State != "ok" || m.Jobs[1].Shortfall != 7702 || m.Jobs[1].State != "budget" || !m.Jobs[3].Next.Equal(now.Add(11*time.Hour)) {
			t.Fatal(m)
		}
		cfg.Speed.AllowOverBudget = true
		if m = dashboardMonitor(cfg, s, past, now.Add(10*time.Minute), nil); m.Jobs[1].Shortfall != 0 || !m.Jobs[0].Overdue {
			t.Fatal(m)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m := dashboardMonitor(cfg, s, past, now, nil)
	if m.Running == nil || *m.Running || !m.Jobs[1].Next.IsZero() {
		t.Fatal("advertised a future check from a stopped daemon", m)
	}
}

func TestMonitorMatchesNewTenureAndUsesOnlyKnownSchedules(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	cfg := config.Config{Groups: []config.Group{{Name: "front", Chain: "whole", GoogleCountry: "US"}},
		Speed: config.Speed{MonthlyBytes: 20 << 30}, Schedule: config.Schedule{ActiveInterval: 2 * time.Hour, HeartbeatInterval: 30 * time.Second}}
	store := history.New(t.TempDir()+"/ledger", 50, 1)
	prior := now.Add(-3 * time.Hour)
	for _, job := range []history.JobStatus{
		{Kind: "google", Group: "front", Node: "A", Expected: "US", State: "mismatch", Country: "CN", At: prior, Next: prior.Add(time.Minute)},
		{Kind: "sweep", Group: "front", State: "running", At: prior},
		{Kind: "start", Group: "*", State: "ok", At: now},
	} {
		if err := store.RecordJob(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	past := history.Snapshot{Selections: map[string]history.SelectionTenure{"front": {Node: "B", Since: now.Add(-time.Hour)}}}
	watch := &history.GoogleRegionObservation{Status: history.GoogleRegionObserved, At: now.Add(-5 * time.Minute), Country: "IR"}
	if err := store.WithLock(ctx, "daemon", func() error {
		m := dashboardMonitor(cfg, store, past, now, []LedgerGroup{{FinalGoogle: watch}})
		if len(m.Jobs) != 5 || m.Jobs[1].State != "waiting" || m.Jobs[1].Country != "" ||
			m.Jobs[2].State != "mismatch" || m.Jobs[2].Country != "IR" || !m.Jobs[2].Next.IsZero() ||
			!m.Jobs[2].LastValid.Equal(watch.At) || !m.Jobs[3].Next.Equal(now.Add(2*time.Hour)) ||
			m.Jobs[4].State != "interrupted" {
			t.Fatalf("stale node or schedule leaked: %+v", m.Jobs)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

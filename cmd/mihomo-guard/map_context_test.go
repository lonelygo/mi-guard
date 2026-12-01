package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

func TestMapContextExportsExactRoutingCurrentBenchmarkAndDecisionEvidence(t *testing.T) {
	fixture, server := newCommandController(t)
	fixture.proxies["fallback"] = model.Proxy{Name: "fallback", Type: "Fallback", Now: "a", All: []string{"a", "b"}}
	dir := t.TempDir()
	corePath := filepath.Join(dir, "core.yaml")
	core := `
proxy-groups:
  - {name: warp, type: select, proxies: [a, b]}
  - {name: fallback, type: fallback, proxies: [a, b]}
  - {name: offline-only, type: select, proxies: [a]}
  - {name: bench, type: select, proxies: [a, b]}
proxies:
  - {name: chain, type: wireguard, dialer-proxy: warp}
rules: ["MATCH,warp"]
`
	if err := os.WriteFile(corePath, []byte(core), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "guard.yaml")
	guardYAML := fmt.Sprintf(`mihomo: {controller: %q, config_path: core.yaml, test_group: bench}
history: {file: records/history.json, samples_per_node: 50}
groups: [{name: warp, chain: chain}]
`, server.URL)
	if err := os.WriteFile(configPath, []byte(guardYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadGuard(configPath)
	if err != nil {
		t.Fatal(err)
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	profile := cfg.DownloadProfile(1, cfg.Speed.ConfirmBytes)
	samples := []model.Sample{
		{At: now.Add(-6 * time.Hour), Node: "a", Provider: "airport", Scope: "front", Kind: "sweep", Profile: profile, Mbps: 10, Attempts: 2, LatencyMS: 40},
		{At: now.Add(-5 * time.Hour), Node: "a", Provider: "airport", Scope: "front", Kind: "confirm", Profile: profile, Mbps: 30, Attempts: 2, LatencyMS: 50},
		{At: now.Add(-4 * time.Hour), Node: "a", Provider: "airport", Scope: "front", Kind: "sweep", Profile: profile, Mbps: 20, Attempts: 2, LatencyMS: 60},
		{At: now.Add(-3 * time.Hour), Node: "a", Provider: "airport", Scope: "front", Kind: "quick", Profile: profile, Mbps: 500, Attempts: 2, LatencyMS: 99},
		{At: now.Add(-2 * time.Hour), Node: "a", Provider: "airport", Scope: "front", Kind: "bench", Profile: profile, Mbps: 900, Attempts: 2, LatencyMS: 1},
		{At: now.Add(-time.Hour), Node: "a", Provider: "other", Scope: "front", Kind: "sweep", Profile: profile, Mbps: 800, Attempts: 2, LatencyMS: 2},
		{At: now.Add(-30 * time.Minute), Node: "a", Provider: "airport", Scope: "chain:a", Kind: "sweep", Profile: profile, Mbps: 700, Attempts: 2, LatencyMS: 3},
	}
	for _, sample := range samples {
		if err := store.Record(context.Background(), sample); err != nil {
			t.Fatal(err)
		}
	}
	for index := 0; index < 105; index++ {
		source, action, before, after := "daemon", "kept", "a", "a"
		if index < 40 {
			action, after = "switched", "b"
		} else if index == 79 {
			action, after = "failed", ""
		} else if index >= 80 {
			source, action, after = "manual", "switched", "b"
		}
		decision := history.Decision{
			ID: fmt.Sprintf("map-%03d", index), At: now.Add(-time.Duration(index) * time.Minute),
			Source: source, Group: "warp", Before: before, After: after, Action: action,
			Trigger: "scheduledSweep", Reason: "actual retained reason",
		}
		if err := store.RecordDecision(context.Background(), decision); errors.Is(err, history.ErrAnalyticsUnavailable) {
			t.Skip("SQLite decision persistence is unavailable without cgo")
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecordDecision(context.Background(), history.Decision{
		ID: "outside", At: now.AddDate(0, 0, -10), Source: "daemon", Group: "warp",
		Before: "a", After: "b", Action: "switched",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := buildMapContext(context.Background(), configPath, "week", "warp", now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Range != "week" || got.Period.Start == nil || got.Period.End == nil ||
		got.Period.Start.Weekday() != time.Monday || !got.Period.End.Equal(now) {
		t.Fatalf("period = %+v", got.Period)
	}
	if got.Routing.Source != "controller" || len(got.Routing.Destinations) != 3 || got.Routing.Destinations[0].ID != "DIRECT" ||
		got.Routing.Destinations[1].ID != "fallback" || got.Routing.Destinations[1].Selectable ||
		got.Routing.Destinations[2].ID != "warp" || !got.Routing.Destinations[2].Selectable {
		t.Fatalf("routing destinations = %+v", got.Routing.Destinations)
	}
	if len(got.ManagedRoutes) != 1 {
		t.Fatalf("managed routes = %+v", got.ManagedRoutes)
	}
	route := got.ManagedRoutes[0]
	if route.Group != "warp" || route.Chain != "chain" || route.Current.Verified == nil || !*route.Current.Verified ||
		route.Current.Node != "a" || route.Current.Provider != "airport" || route.Current.Scope != "front" || route.Benchmark == nil {
		t.Fatalf("managed route = %+v", route)
	}
	if route.Benchmark.Profile != profile.Target || route.Benchmark.Streams != 1 || route.Benchmark.SampleCount != 3 ||
		route.Benchmark.MedianMbps == nil || *route.Benchmark.MedianMbps != 20 ||
		route.Benchmark.BandwidthAt == nil || !route.Benchmark.BandwidthAt.Equal(now.Add(-4*time.Hour)) ||
		route.Benchmark.HTTPDelayMS == nil || *route.Benchmark.HTTPDelayMS != 99 ||
		route.Benchmark.MeasuredAt == nil || !route.Benchmark.MeasuredAt.Equal(now.Add(-3*time.Hour)) {
		t.Fatalf("comparable daemon benchmark = %+v", route.Benchmark)
	}
	if got.Decisions.RetainedCount != 105 || got.Decisions.PresentationCount != 100 ||
		got.Decisions.RetainedAutomaticSwitchCount != 40 || !got.Decisions.Truncated || len(got.Decisions.Items) != 100 {
		t.Fatalf("decision counts = %+v", got.Decisions)
	}
	if event := got.Decisions.Items[0]; event.Group != "warp" || event.Source != "daemon" || event.Action != "switched" ||
		event.Before != "a" || event.After != "b" || event.Trigger != "scheduledSweep" || event.Reason != "actual retained reason" {
		t.Fatalf("decision event = %+v", event)
	}
	var kept, failed, manual bool
	for _, event := range got.Decisions.Items {
		kept = kept || event.Source == "daemon" && event.Action == "kept" && event.Before == event.After
		failed = failed || event.Source == "daemon" && event.Action == "failed" && event.After == ""
		manual = manual || event.Source == "manual" && event.Action == "switched"
	}
	if !kept || !failed || !manual {
		t.Fatalf("decision classifications missing: kept=%v failed=%v manual=%v", kept, failed, manual)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{server.URL, dir, "records/history.json", "core.yaml"} {
		if strings.Contains(string(encoded), private) {
			t.Errorf("map context disclosed %q", private)
		}
	}

	unknown, err := buildMapContext(context.Background(), configPath, "day", "not configured", now)
	if err != nil || unknown.Decisions.RetainedCount != 0 || !hasMapMissing(unknown, "attribution", "not configured", "group-not-found") {
		t.Fatalf("unknown exact group = %+v, %v", unknown, err)
	}

	server.Close()
	offline, err := buildMapContext(context.Background(), configPath, "week", "warp", now)
	if err != nil || offline.Routing.Source != "config" || len(offline.Routing.Destinations) != 4 ||
		offline.Decisions.RetainedCount != 105 || offline.ManagedRoutes[0].Current.Verified != nil ||
		!hasMapMissing(offline, "attribution", "", "controller-unavailable") {
		t.Fatalf("offline context = %+v, %v", offline, err)
	}
}

func TestMapContextReadDoesNotCreateMissingLedgerOrAnalytics(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "guard.yaml")
	if err := os.WriteFile(configPath, []byte(`mihomo: {controller: "http://127.0.0.1:1", config_path: missing-core.yaml}
history: {file: absent/history.json}
groups: [{name: standalone, mode: selector}]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := buildMapContext(context.Background(), configPath, "live", "", time.Now())
	if err != nil || !hasMapMissing(got, "routing", "", "core-config-unavailable") ||
		!hasMapMissing(got, "attribution", "", "controller-unavailable") {
		t.Fatalf("read-only missing context = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "absent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("map-context created history directory: %v", err)
	}
	output, err := os.CreateTemp(t.TempDir(), "map-context-stdout")
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = output
	runErr := run(context.Background(), []string{"map-context", "-c", configPath, "--range", "live", "--group", "missing"})
	os.Stdout = stdout
	if closeErr := output.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	encoded, readErr := os.ReadFile(output.Name())
	var command MapContext
	if runErr != nil || readErr != nil || json.Unmarshal(encoded, &command) != nil || command.Range != "live" ||
		!hasMapMissing(command, "attribution", "missing", "group-not-found") {
		t.Fatalf("map-context command = %s, run=%v read=%v", encoded, runErr, readErr)
	}
	if _, err := mapContextPeriod("year", time.Now()); err == nil {
		t.Fatal("invalid range accepted")
	}
}

func hasMapMissing(got MapContext, scope, group, code string) bool {
	for _, missing := range got.Missing {
		if missing.Scope == scope && missing.Group == group && missing.Code == code {
			return true
		}
	}
	return false
}

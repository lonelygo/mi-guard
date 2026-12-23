package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSelectorPolicy(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	load := func(body string) (Config, error) {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return LoadGuard(p)
	}
	c, err := load("groups: [{name: US, mode: selector, follow_group: front}, {name: SG, mode: selector}]\nselection: {sync_direct_on_warp_switch: false, google_country: {US: US}}")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Groups) != 2 || c.Selection.Follower(c.Groups[0]) != "front" || c.Selection.Follower(c.Groups[1]) != "" || c.Groups[0].GoogleCountry != "US" {
		t.Fatalf("bad independent groups %+v", c.Groups)
	}
	if c.Selection.ManualBandwidthPct != 50 || c.Selection.ManualLatencyPct != 150 || c.LongConnection.Idle != 75*time.Second || c.LongConnection.Interval != 0 || c.AppWatch.Enabled {
		t.Fatal("unsafe defaults")
	}
	for _, body := range []string{
		"groups: [{name: US, mode: selector, follow_group: US}]",
		"groups: [{name: US, mode: selector, follow_group: mi-guard-bench}]",
		"groups: [{name: US, mode: selector, follow_group: front}, {name: front, mode: selector}]",
		"groups: [{name: A, mode: selector, follow_group: f}, {name: B, mode: selector, follow_group: f}]",
		"groups: [{name: A, chain: warp, follow_group: f}]",
		"selection: {manual_bandwidth_pct: 101}", "selection: {manual_latency_pct: 99}", "selection: {manual_latency_pct: .nan}",
		"app_watch: {enabled: true, log_path: ''}", "long_connection: {interval: 2s}", "long_connection: {targets: [http://example.test]}",
		"long_connection: {targets: ['https://key@example.test']}", "long_connection: {targets: ['https://example.test/path']}",
		"long_connection: {targets: []}", "long_connection: {idle: 0s}", "long_connection: {ping_interval: 80s}",
	} {
		if _, err := load(body); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

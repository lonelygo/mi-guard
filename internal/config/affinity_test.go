package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExitAffinityConfiguration(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "guard.yaml")
	load := func(y string) (Config, error) {
		t.Helper()
		if err := os.WriteFile(cfg, []byte(y), 0600); err != nil {
			t.Fatal(err)
		}
		return LoadGuard(cfg)
	}
	group := "groups: [{name: general, mode: selector, ip_affinity: '🇺🇲 US-Stable'}, {name: '🇺🇲 US-Stable', mode: selector, ip_affinity: current}]\n"
	c, err := load(group)
	if err != nil || len(c.Groups) != 2 || c.Groups[0].AffinityGroup() != "🇺🇲 US-Stable" || c.Groups[1].AffinityGroup() != c.Groups[1].Name || c.Selection.IPAffinityMaxAge != 30*time.Minute {
		t.Fatalf("groups %+v %v", c.Groups, err)
	}
	if old, err := load("groups: [{name: normal, mode: selector}]"); err != nil || old.Groups[0].AffinityGroup() != "" {
		t.Fatal("unrequested affinity")
	}
	selective, err := load(group + "long_connection: {interval: 12h, groups: ['🇺🇲 US-Stable']}")
	if err != nil || selective.LongConnection.Scheduled("general") || !selective.LongConnection.Scheduled("🇺🇲 US-Stable") {
		t.Fatal(selective.LongConnection, err)
	}
	for _, y := range []string{
		group + "long_connection: {groups: [other]}",
		group + "long_connection: {groups: [general,general]}",
		"groups: [{name: group, mode: selector, ip_affinity: unknown}]",
		"groups: [{name: group, chain: wg, ip_affinity: current}]",
		"groups: [{name: A, mode: selector, ip_affinity: B},{name: B, chain: wg}]",
		"groups: [{name: A, mode: selector, ip_affinity: B},{name: B,mode: selector, ip_affinity: A}]",
		group + "selection: {google_country: {general: SG, '🇺🇲 US-Stable': US}}",
		group + "speedtest: {trace_url: ''}",
		group + "selection: {ip_affinity_max_age: 0s}",
		group + "selection: {ip_affinity_max_age: 25h}",
	} {
		if _, err := load(y); err == nil {
			t.Errorf("accepted %s", y)
		}
	}
}

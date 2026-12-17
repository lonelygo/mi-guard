package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCountrySelectorsAreExplicitAndIndependent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guard.yaml")
	yaml := `groups:
  - {name: warp1, chain: exit1, direct: direct1, exclude_regex: "ignore", min_mbps: 3}
  - {name: warp2, chain: exit2}
  - {name: other, chain: exit3, direct: legacy}
selection:
  follow_groups: {warp2: direct2}
  google_country: {warp1: US, direct1: US, warp2: SG, direct2: SG}
`
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Groups) != 5 || c.Groups[3].Name != "direct1" || c.Groups[3].Mode != GroupModeSelector ||
		c.Groups[3].GoogleCountry != "US" || c.Groups[3].MinMbps != 3 || c.Groups[3].Exclude != "ignore" ||
		c.Groups[4].Name != "direct2" || c.Groups[4].GoogleCountry != "SG" || c.Groups[0].GoogleCountry != "US" {
		t.Fatalf("groups = %+v", c.Groups)
	}
	if c.Selection.Follower(c.Groups[0]) != "" || c.Selection.Follower(c.Groups[1]) != "" || c.Selection.Follower(c.Groups[2]) != "legacy" {
		t.Fatal("multiple owners for protected direct group, or unrelated follow mapping changed")
	}
	if !c.Notifications.Region || c.Schedule.GoogleInterval != 30*time.Minute || c.Schedule.GoogleRetry != time.Minute {
		t.Fatal("country defaults were lost")
	}
	for _, bad := range []string{"misspelled: US", "direct1: FR", "direct1: us", "exit1: US", "mi-guard-bench: SG"} {
		input := strings.Replace(yaml, "direct1: US", bad, 1)
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadGuard(path); err == nil {
			t.Errorf("accepted invalid country target %s", bad)
		}
	}
}

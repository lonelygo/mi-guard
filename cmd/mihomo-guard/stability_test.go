package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
)

func TestStabilityReportsKeepPartialResultsAndRestoreErrors(t *testing.T) {
	var out bytes.Buffer
	rows := []history.StabilityEvent{{RoundID: "p", RoundSize: 2, Node: "n", Outcome: "ok"}}
	for _, err := range []error{nil, history.ErrBudget, errors.New("sensitive details")} {
		out.Reset()
		if e := writeStabilityResult(&out, rows, err, true); e != nil {
			t.Fatal(e)
		}
		var report struct {
			Readings []history.StabilityEvent
			Warning  string
		}
		if e := json.Unmarshal(out.Bytes(), &report); e != nil || (report.Warning != "") != (err != nil) || strings.Contains(out.String(), "sensitive") || len(report.Readings) != 1 || report.Readings[0].RoundSize != 2 {
			t.Fatal(out.String(), e)
		}
	}
	out.Reset()
	if writeStabilityResult(&out, rows, guard.ErrExitRestore, true) == nil || out.Len() != 0 {
		t.Fatal("restore failure hidden")
	}
	if writeStabilityResult(&out, rows, history.ErrBudget, false) == nil || out.Len() != 0 {
		t.Fatal("default CLI lost failure")
	}
	var legacy []history.StabilityEvent
	if writeStabilityResult(&out, rows, nil, false) != nil || json.Unmarshal(out.Bytes(), &legacy) != nil || len(legacy) != 1 {
		t.Fatal(out.String())
	}
}

func TestOfflineSelectorControlsAndStability(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "guard.yaml")
	if err := os.WriteFile(path, []byte("mihomo: {config_path: missing.yaml}\nhistory: {file: ledger.json}\ngroups: [{name: Main, mode: selector, exclude_regex: ^T, follow_group: Aux}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := writeStability(ctx, &b, path, stabilityOptions{days: 7}); err != nil || len(bytes.TrimSpace(b.Bytes())) == 0 {
		t.Fatal(err, b.String())
	}
	for _, o := range []controlOptions{{mode: "pause", group: "Unknown"}, {mode: "pin", group: "Main", ttl: 25 * time.Hour}, {mode: "resume", group: "Main", allowHard: true}} {
		if err := writeControl(ctx, &b, path, o); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
	b.Reset()
	if err := writeControl(ctx, &b, path, controlOptions{mode: "pause", group: "Main"}); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	if err := writeDashboardHistory(&b, path); err != nil {
		t.Fatal(err)
	}
	var v DashboardSnapshot
	if err := json.Unmarshal(b.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	g := v.Groups[0]
	if g.Control == nil || g.Control.Mode != "pause" || g.FollowGroup != "Aux" || g.Exclude != "^T" || g.ManualBandwidthPct != 50 || g.ManualLatencyPct != 150 {
		t.Fatal(g)
	}
	if err := writeControl(ctx, &b, path, controlOptions{mode: "resume", group: "Main"}); err != nil {
		t.Fatal(err)
	}
	c, err := history.New(filepath.Join(dir, "ledger.json"), 20, 1).Control("Main")
	if err != nil || c.Mode != "" {
		t.Fatal(c, err)
	}
}

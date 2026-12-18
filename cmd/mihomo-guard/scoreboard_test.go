//go:build cgo

package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/scoreboard"
)

func TestScoreboardReadsOnlyAndExportsEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("read mutated %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/proxies":
			fmt.Fprint(w, `{"proxies":{"direct":{"type":"Selector","name":"direct","all":["=a","b","https://secret.invalid/x"],"now":"=a"},"=a":{"name":"=a","type":"Vless"},"b":{"name":"b","type":"Trojan"}}}`)
		case "/providers/proxies":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "guard.yaml")
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`mihomo: {controller: %q, secret: private-test, config_path: missing.yaml, test_group: bench}
selection: {google_country: {direct: US}}
groups: [{name: direct, mode: selector}]
history: {file: records/history.json}
`, srv.URL)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var out bytes.Buffer
	now := time.Now().UTC()
	read := func(opts scoreOptions) {
		t.Helper()
		out.Reset()
		if err := writeScoreboard(ctx, &out, path, opts, now); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "secret.invalid") || strings.Contains(out.String(), "private-test") {
			t.Fatal("private strings leaked")
		}
	}
	opts := scoreOptions{days: 7}
	read(opts)
	if _, err := os.Stat(filepath.Join(dir, "records")); !os.IsNotExist(err) {
		t.Fatal("reading empty board created history")
	}
	store := history.New(filepath.Join(dir, "records/history.json"), 50, 1)
	if err := store.RecordExit(ctx, history.ExitObservation{Group: "direct", Node: "=a", At: now.Add(-time.Hour), IP: "1.1.1.1", Country: "US", Google: &history.GoogleRegionObservation{At: now.Add(-time.Hour), Country: "CN", Status: "observed"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordCountryWatch(ctx, "direct", "", history.CountryWatch{Node: "b", Expected: "US",
		Google: history.GoogleRegionObservation{At: now.Add(-time.Minute), Reason: "timeout", Status: "unknown"}}); err != nil {
		t.Fatal(err)
	}
	read(opts)
	var b scoreboard.Board
	if err := json.Unmarshal(out.Bytes(), &b); err != nil || len(b.Groups) != 1 || len(b.Groups[0].Nodes) != 2 || b.Groups[0].MatchingIPs != 0 || len(b.Groups[0].Addresses) != 1 {
		t.Fatalf("board: %s %v", out.String(), err)
	}
	if n := b.Groups[0].Nodes[1]; n.Name != "b" || n.Unknown != 1 || n.Latest.IP != "" {
		t.Fatal("legacy country watch missing or paired to the wrong IP", n.Name, n.Unknown)
	}
	read(scoreOptions{days: 1, csv: true})
	items, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(items) != 3 || !strings.Contains(strings.Join(items[1], ","), "'=a") {
		t.Fatalf("csv %q %v", items, err)
	}
	srv.Close()
	read(opts)
	if !strings.Contains(out.String(), "1.1.1.1") || !strings.Contains(out.String(), "warnings") {
		t.Fatal("offline results unavailable", out.String())
	}
	for _, v := range []scoreOptions{{days: -1}, {days: 94}, {days: 7, survey: true}, {days: 1, group: "absent"}} {
		if err := writeScoreboard(ctx, &out, path, v, now); err == nil {
			t.Fatalf("accepted options %+v", v)
		}
	}
}

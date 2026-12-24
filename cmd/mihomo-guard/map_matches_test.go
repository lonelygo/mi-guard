//go:build cgo

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/history"
)

func TestReadPinnedMatchesIsLocalScopedAndOptIn(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "guard.yaml")
	today := time.Now()
	now := time.Date(today.Year(), today.Month(), today.Day(), 12, 0, 0, 0, time.Local)
	s := history.New(filepath.Join(dir, "history.json"), 10, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("pinned lookup contacted controller") }))
	defer server.Close()
	config := func(line string) {
		text := fmt.Sprintf("mihomo: {controller: %q, config_path: core.yaml}\nhistory: {file: history.json}\nflight_map: {%s}\n", server.URL, line)
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b := history.RouteBucket{Start: now.Add(-time.Second), Chain: "fallback → SG", Entry: "SG", Target: "NL", DownloadBytes: 9, Connections: 9}
	var matches []history.MatchDelta
	for i := 0; i < 9; i++ {
		matches = append(matches, history.MatchDelta{RouteKey: b.MatchKey(), Start: b.Start, MatchPeer: history.MatchPeer{Destination: fmt.Sprintf("test%d.example:443", i), Application: "Demo"}, Connections: 1, DownloadBytes: 1})
	}
	if err := s.AddRoutePoll(ctx, []history.RouteBucket{b}, matches, "sample"); err != nil {
		t.Fatal(err)
	}
	read := func(page int) map[string]any {
		t.Helper()
		var buf bytes.Buffer
		if err := writeMatchContext(ctx, &buf, path, "day", b.MatchKey(), page, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var data struct {
			MatchHistory map[string]any `json:"matchHistory"`
		}
		if err := json.Unmarshal(buf.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.MatchHistory
	}
	for _, v := range []string{"record_history: true", "record_history: false, record_match_details: true"} {
		config(v)
		got := read(0)
		if got["enabled"] != false || got["items"] != nil || got["total"] != float64(0) {
			t.Fatalf("disabled history leaked: %v", got)
		}
	}
	config("record_history: true, record_match_details: true")
	for i := 0; i < 2; i++ {
		got := read(i)
		if got["enabled"] != true || got["total"] != float64(9) || got["connections"] != float64(9) || got["pageSize"] != float64(matchPageSize) {
			t.Fatalf("miscount: %v", got)
		}
		items := got["items"].([]any)
		if len(items) != matchPageSize || items[0].(map[string]any)["destination"] != fmt.Sprintf("test%d.example:443", i*matchPageSize) {
			t.Fatalf("wrong page %v", got)
		}
	}
	for _, invalid := range []struct {
		period, key string
		page        int
	}{{"live", b.MatchKey(), 0}, {"day", "bad", 0}, {"day", b.MatchKey(), -1}} {
		if err := writeMatchContext(ctx, &bytes.Buffer{}, path, invalid.period, invalid.key, invalid.page, now); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
}

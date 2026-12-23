package appwatch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var epoch = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

const response = "URL: https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse ResponseID: omit-private-id"

func route(n string) Route {
	return Route{"US", n, "daily-cloudcode-pa.googleapis.com", "language_server", epoch}
}
func logLine(s int, src, message string) string {
	return fmt.Sprintf("ERROR: logging before google.Init: I%s    73 %s.go:271] %s\n", epoch.Add(time.Duration(s)*time.Second).Format("0102 15:04:05.000000"), src, message)
}
func add(t *testing.T, c *Collector, s int, input string, routes ...Route) []Incident {
	t.Helper()
	f, e := os.OpenFile(c.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.WriteString(input)
	if f.Close() != nil || e != nil {
		t.Fatal("log fixture write")
	}
	out, e := c.Poll(epoch.Add(time.Duration(s)*time.Second), routes)
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func TestDeduplicatesOneRetrySeriesAcrossRoutes(t *testing.T) {
	c := New(filepath.Join(t.TempDir(), "language_server.log"))
	retry := "Run: attempt 1 failed (stream reading error: local error: tls: bad record MAC), retrying in 4s"
	if got := add(t, c, 0, logLine(-2, "http_helpers", response)+logLine(-1, "machine_generate", retry)); len(got) != 0 {
		t.Fatal(got)
	}
	add(t, c, 2, logLine(1, "http_helpers", response), route("RL"))
	partial := logLine(3, "machine_generate", retry)
	if got := add(t, c, 3, partial[:len(partial)-2], route("RL")); len(got) > 0 {
		t.Fatal(got)
	}
	first := add(t, c, 4, partial[len(partial)-2:], route("RL"))
	if len(first) != 1 || first[0].Attempts != 1 || first[0].Errors["tls_record"] != 1 || first[0].Node != "RL" {
		t.Fatal(first)
	}
	add(t, c, 8, logLine(7, "http_helpers", response), route("TJ"))
	terminal := logLine(9, "errorreport", "agent executor error: stream reading error: unexpected EOF")
	got := add(t, c, 10, terminal+terminal)
	if len(got) != 1 || got[0].Node != "" || got[0].Group != "" || got[0].Start != first[0].Start || got[0].Attempts != 2 || got[0].Errors["eof"] != 1 || first[0].Errors["eof"] != 0 || strings.Contains(fmt.Sprint(got), "omit-private-id") {
		t.Fatalf("bad merge %+v -> %+v", first, got)
	}
}

func TestRequiresConsistentEvidence(t *testing.T) {
	other := route("other")
	other.Host = "calendar.google.com"
	late := route("RL")
	late.StartedAt = epoch.Add(2 * time.Second)
	for _, tc := range []struct {
		name   string
		routes []Route
		want   string
	}{
		{"unique", []Route{route("RL"), other}, "RL"},
		{"two concurrent", []Route{route("RL"), route("TJ")}, ""},
		{"no matching", []Route{other}, ""},
		{"new socket after response", []Route{late}, ""},
		{"unknown", []Route{route(""), route("RL")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New(filepath.Join(t.TempDir(), "log"))
			add(t, c, 0, "")
			add(t, c, 2, logLine(1, "http_helpers", response), tc.routes...)
			got := add(t, c, 4, logLine(3, "machine_generate", "Run: attempt 1 failed (stream reading error: connection reset by peer)"))
			if len(got) != 1 || got[0].Node != tc.want || got[0].Errors["reset"] != 1 {
				t.Fatalf("%+v", got)
			}
		})
	}
}
func TestLogRotateAndTruncate(t *testing.T) {
	for _, rename := range []bool{false, true} {
		c := New(filepath.Join(t.TempDir(), "log"))
		add(t, c, 0, strings.Repeat("old\n", 70))
		if rename {
			if err := os.Rename(c.path, c.path+".old"); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(c.path, []byte(logLine(2, "http_helpers", response)+strings.Repeat("new filler\n", 70)), 0600); err != nil {
			t.Fatal(err)
		}
		add(t, c, 3, "", route("RL"))
		got := add(t, c, 5, logLine(4, "machine_generate", "Run: attempt 1 failed (stream reading error: context deadline exceeded)"))
		if len(got) != 1 || got[0].Node != "RL" || got[0].Errors["timeout"] != 1 {
			t.Fatal(got)
		}
	}
}

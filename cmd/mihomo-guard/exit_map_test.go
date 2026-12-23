package main

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

func TestExitMapMergesOnlyDirectAliasesAndKeepsLastAttempt(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	before, after := now.Add(-time.Hour), now.Add(-time.Minute)
	groups := []guard.ExitGroup{
		{Name: "front", Chain: "W", Current: "a", Nodes: []string{"a", "b", "c"}},
		{Name: "direct", Current: "b", Nodes: []string{"a", "b", "c"}},
	}
	live := map[string]model.Proxy{"a": {Name: "a", Provider: "new"}}
	events := []history.ScoreEvent{
		{Kind: "exit", Group: "front", Node: "a", At: after, TraceAt: &after, IP: "8.8.8.8", Google: "US", CF: "US"},
		{Kind: "exit", Group: "front", Node: "a", Chain: "W", At: now, TraceAt: &now, IP: "9.9.9.9", Google: "IR"},
		{Kind: "exit", Group: "direct", Node: "a", At: before, TraceAt: &before, IP: "1.1.1.1", Google: "CN", CF: "US"},
		{Kind: "exit", Group: "direct", Node: "b", At: before, TraceAt: &before, IP: "1.1.1.1"},
		{Kind: "exit", Group: "direct", Node: "b", At: after, TraceAt: &after, IP: "8.8.8.8"},
		{Kind: "exit", Group: "direct", Node: "a", At: now, Reason: "timeout"},
		{Kind: "exit", Group: "gone", Node: "gone", At: now, TraceAt: &now, IP: "8.8.4.4"},
	}
	profile := model.DownloadProfile{Streams: 1, TotalBytes: 1048576, Target: "sample"}
	samples := []model.Sample{
		{At: before, Node: "a", Provider: "new", Kind: "confirm", Scope: "front", Profile: profile, Attempts: 2, Mbps: 7.2, LatencyMS: 157},
		{At: now, Node: "a", Provider: "old", Kind: "sweep", Scope: "front", Profile: profile, Attempts: 2, Mbps: 78},
		{At: now, Node: "a", Provider: "new", Kind: "heartbeat", Scope: "W", Profile: profile, Attempts: 2, Mbps: 99},
		{At: before, Node: "b", Kind: "sweep", Scope: "front", Profile: profile, Attempts: 2, Mbps: 99},
		{At: now, Node: "b", Kind: "quick", Scope: "front", Profile: profile, Attempts: 2, Failures: 1, LatencyMS: 0, Error: "failed"},
	}
	rows, changes := mapExitRows(groups, live, events, samples, now, nil)
	if len(rows) != 4 || rows[0].Name != "a" || !slices.Equal(rows[0].Groups, []string{"front", "direct"}) ||
		rows[0].Trace.IP != "8.8.8.8" || rows[0].LastAttempt.Reason != "timeout" || rows[0].Trace.Google != "US" ||
		rows[0].Measurement.Mbps != 7.2 || *rows[0].Measurement.Delay != 157 || !rows[0].ChangedAt.Equal(after) ||
		rows[1].Measurement.Mbps != 0 || *rows[1].Measurement.Delay != 0 || rows[2].Trace != nil ||
		rows[3].Chain != "W" || rows[3].Trace.Google != "IR" || rows[3].Measurement != nil {
		t.Fatalf("%+v", rows)
	}
	if len(changes) != 1 || len(changes[0].Members) != 2 || changes[0].Before != "1.1.1.1" || changes[0].After != "8.8.8.8" {
		t.Fatal(changes)
	}
	if encoded, err := json.Marshal(rows); err != nil || !json.Valid(encoded) {
		t.Fatal(err)
	}
	archive, _ := mapExitRows(nil, nil, events, samples, now, nil)
	if len(archive) != 4 || archive[2].Name != "gone" || len(archive[0].Selected) != 0 {
		t.Fatalf("offline lost history / invented selection: %+v", archive)
	}
}

func TestEntryAddressesStayWithTheirOwnEvidence(t *testing.T) {
	now := time.Now().UTC()
	events := []history.ScoreEvent{
		{Kind: history.ScoreExit, Group: "G", Node: "a", At: now, TraceAt: &now, IP: "8.8.8.8", EntryIP: "1.1.1.1"},
		{Kind: history.ScoreExit, Group: "G", Node: "b", At: now, TraceAt: &now, IP: "8.8.8.8"},
		{Kind: history.ScoreExit, Group: "G", Node: "c", At: now, EntryIP: "4.2.2.2", Google: "US"},
		{Kind: history.ScoreExit, Group: "G", Node: "a", Chain: "W", At: now, TraceAt: &now, IP: "8.8.8.8", EntryIP: "1.1.1.1"},
	}
	sample := model.Sample{At: now, Node: "a", Kind: "bench", Scope: "front", Mbps: 42,
		Profile:  model.DownloadProfile{Streams: 3, TotalBytes: 1024, Target: "target"},
		EntryIPs: [model.MaxDownloadStreams]string{"9.9.9.9", "4.2.2.2", "9.9.9.9"}}
	regions := locateEntries(config.Config{}, events, []model.Sample{sample})
	regions["9.9.9.9"] = "HK"
	rows, _ := mapExitRows(nil, nil, events, []model.Sample{sample}, now, regions)
	want := []entryLocation{{"9.9.9.9", "HK", 2}, {"4.2.2.2", "", 1}}
	if rows[0].Trace.EntryIP != "1.1.1.1" || !slices.Equal(rows[0].Measurement.Entries, want) || !slices.Equal(dashboardSample(sample, regions).Entries, want) {
		t.Fatalf("wrong peer attribution: %+v %+v", rows[0].Trace, rows[0].Measurement)
	}
	for _, e := range events[1:] {
		if e.EntryIP != "" || e.EntryCountry != "" {
			t.Fatalf("invented a peer from sibling, chain or region lookup: %+v", e)
		}
	}
	sample.EntryIPs[2] = ""
	if len(downloadEntries(sample, regions)) != 0 {
		t.Fatal("showed partial peers")
	}
}

func TestExitMapFocusAndSurveyArguments(t *testing.T) {
	now := time.Now().UTC()
	fresh := history.ExitChange{At: now, ID: "current"}
	prev := history.ExitChange{At: now.Add(-time.Hour), ID: "previous"}
	list := mergeExitChanges([]history.ExitChange{fresh, prev}, []history.ExitChange{fresh, prev}, "previous")
	if len(list) != 2 || list[0].ID != prev.ID {
		t.Fatal(list)
	}
	for _, o := range []exitMapOptions{{group: "test"}, {survey: true}, {group: "test", survey: true, event: "id"}} {
		err := writeExitMap(context.Background(), io.Discard, "missing", o)
		if err == nil || err.Error() != "补测请使用 exit-map --survey -g 完整组名" {
			t.Fatal(o, err)
		}
	}
}

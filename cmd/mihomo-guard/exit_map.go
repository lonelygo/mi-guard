package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

type exitMapOptions struct {
	survey       bool
	group, event string
}

type exitMapReport struct {
	GeneratedAt     time.Time            `json:"generatedAt"`
	Online          bool                 `json:"online"`
	Groups          []guard.ExitGroup    `json:"groups"`
	Nodes           []mapExitNode        `json:"nodes"`
	Changes         []history.ExitChange `json:"changes"`
	Warnings        []string             `json:"warnings,omitempty"`
	ProbeBytes      int64                `json:"probeBytes"`
	Remaining       *int64               `json:"remainingBytes,omitempty"`
	AllowOverBudget bool                 `json:"allowOverBudget"`
}
type mapExitNode struct {
	Name        string              `json:"name"`
	Chain       string              `json:"chain,omitempty"`
	Groups      []string            `json:"groups"`
	Selected    []string            `json:"selected,omitempty"`
	Trace       *history.ScoreEvent `json:"trace,omitempty"`
	LastAttempt *history.ScoreEvent `json:"lastAttempt,omitempty"`
	Measurement *exitMeasurement    `json:"measurement,omitempty"`
	ChangedAt   time.Time           `json:"changedAt,omitzero"`
}

type exitMeasurement struct {
	Entries []entryLocation `json:"entries,omitempty"`
	At      time.Time       `json:"at"`
	Kind    string          `json:"kind"`
	Streams int             `json:"streams"`
	Bytes   int64           `json:"bytes"`
	Mbps    float64         `json:"mbps,omitempty"`
	Delay   *int            `json:"delayMs,omitempty"`
}

type atlasKey struct{ node, chain string }

// A configured selector and a front can refer to the same physical member.
// Only a verified final connection supplies evidence for a chain exit.
func mapExitRows(groups []guard.ExitGroup, live map[string]model.Proxy, records []history.ScoreEvent, samples []model.Sample, now time.Time, regions map[string]string) ([]mapExitNode, []history.ExitChange) {
	rows := map[atlasKey]*mapExitNode{}
	get := func(id atlasKey) *mapExitNode {
		if rows[id] == nil {
			rows[id] = &mapExitNode{Name: id.node, Chain: id.chain}
		}
		return rows[id]
	}
	for _, g := range groups {
		for _, name := range g.Nodes {
			row := get(atlasKey{name, ""})
			row.Groups = append(row.Groups, g.Name)
			if name == g.Current {
				row.Selected = append(row.Selected, g.Name)
				if g.Chain != "" {
					out := get(atlasKey{name, g.Chain})
					out.Groups = []string{g.Name}
					out.Selected = []string{g.Name}
				}
			}
		}
	}
	// Use Trace time rather than Google completion order. A newer failed
	// Trace cannot erase the last proven address or attach a country to it.
	var observed []*history.ScoreEvent
	for i := range records {
		e := &records[i]
		if e.Kind != history.ScoreExit || e.At.After(now) {
			continue
		}
		id := atlasKey{e.Node, e.Chain}
		row := rows[id]
		if live == nil {
			row = get(id)
			if !slices.Contains(row.Groups, e.Group) {
				row.Groups = append(row.Groups, e.Group)
			}
		}
		if row != nil && (row.LastAttempt == nil || e.At.After(row.LastAttempt.At)) {
			row.LastAttempt = e
		}
		if ip, ok := model.CanonicalPublicIP(e.IP); ok && ip == e.IP && e.TraceAt != nil && !e.TraceAt.After(now) {
			observed = append(observed, e)
		}
	}
	slices.SortStableFunc(observed, func(a, b *history.ScoreEvent) int { return a.TraceAt.Compare(*b.TraceAt) })
	prev := map[atlasKey]*history.ScoreEvent{}
	var changes []history.ExitChange
	for _, e := range observed {
		id := atlasKey{e.Node, e.Chain}
		row := rows[id]
		last := prev[id]
		if last != nil && last.IP != e.IP && e.TraceAt.After(*last.TraceAt) {
			if row != nil {
				row.ChangedAt = *e.TraceAt
			}
			m := history.ExitChangeMember{Previous: observationOf(last), Current: observationOf(e), Source: e.Source}
			merged := false
			for i := len(changes) - 1; i >= 0 && e.TraceAt.Sub(changes[i].At) < history.ExitChangeWindow; i-- {
				if changes[i].CanMerge(m) {
					changes[i].Members = append(changes[i].Members, m)
					merged = true
					break
				}
			}
			if !merged {
				changes = append(changes, history.NewExitChange(m))
			}
		}
		prev[id] = e
		if row != nil {
			row.Trace = e
		}
	}
	for _, s := range samples {
		row := rows[atlasKey{s.Node, ""}]
		if row == nil || s.Scope != "front" || !s.Profile.Known() || s.At.After(now) || row.Measurement != nil && !s.At.After(row.Measurement.At) {
			continue
		}
		if p := live[s.Node].Provider; p != "" && s.Provider != "" && s.Provider != p {
			continue
		}
		m := &exitMeasurement{At: s.At, Kind: s.Kind, Streams: s.Profile.Streams, Bytes: s.Profile.TotalBytes}
		if s.Error == "" && s.Failures == 0 && s.Mbps > 0 {
			m.Mbps = s.Mbps
			m.Entries = downloadEntries(s, regions)
		}
		if ms, ok := s.ProbeLatency(); ok {
			m.Delay = &ms
		}
		row.Measurement = m
	}
	result := make([]mapExitNode, 0, len(rows))
	for _, row := range rows {
		if row.Trace == row.LastAttempt {
			row.LastAttempt = nil
		}
		result = append(result, *row)
	}
	slices.SortFunc(result, func(a, b mapExitNode) int {
		if c := cmp.Compare(a.Chain, b.Chain); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	slices.Reverse(changes)
	return result, changes
}

func observationOf(e *history.ScoreEvent) history.ExitObservation {
	o := history.ExitObservation{Node: e.Node, Group: e.Group, Chain: e.Chain, At: *e.TraceAt, IP: e.IP, Country: e.CF, Colo: e.Colo}
	if e.Google != "" || e.Reason != "" {
		state := history.GoogleRegionObserved
		if e.Google == "" {
			state = history.GoogleRegionUnknown
		}
		o.Google = &history.GoogleRegionObservation{At: e.At, Country: e.Google, Reason: e.Reason, Status: state}
	}
	return o
}

// The durable event is authoritative for notification links. Build a
// read-only view of earlier verified changes for users upgrading from 0.7.x.
func mergeExitChanges(saved, reconstructed []history.ExitChange, focus string) []history.ExitChange {
	seen := map[string]bool{}
	out := make([]history.ExitChange, 0)
	for _, list := range [][]history.ExitChange{saved, reconstructed} {
		for _, e := range list {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b history.ExitChange) int {
		if a.ID == focus && a.ID != b.ID {
			return -1
		}
		if b.ID == focus && a.ID != b.ID {
			return 1
		}
		return b.At.Compare(a.At)
	})
	return out[:min(len(out), 100)]
}

func writeExitMap(ctx context.Context, out io.Writer, path string, o exitMapOptions) error {
	if o.survey != (o.group != "") || o.survey && o.event != "" {
		return errors.New("补测请使用 exit-map --survey -g 完整组名")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return errors.New("无法读取 guard 配置")
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	r := guard.Runner{Cfg: cfg, Store: store, Core: mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret)}
	if o.survey {
		result, err := r.SurveyExitGroup(ctx, o.group)
		if err != nil {
			reason := "请检查隔离测速入口和组成员"
			switch {
			case errors.Is(err, history.ErrBudget):
				reason = "本期剩余额度不足"
			case errors.Is(err, guard.ErrExitChanged):
				reason = "组成员或当前选择已变化"
			case errors.Is(err, guard.ErrExitRestore):
				reason = "未能确认测速专用组已还原"
			case errors.Is(err, guard.ErrSurveyLimited):
				reason = "Google 已限流，请稍后再试"
			case errors.Is(err, guard.ErrExitPersistence):
				reason = "无法保存观测记录"
			}
			return fmt.Errorf("已检查 %d/%d，%s", result.Checked, result.Total, reason)
		}
		return json.NewEncoder(out).Encode(result)
	}
	report := exitMapReport{ProbeBytes: probe.GoogleCountryReadLimit, AllowOverBudget: cfg.Speed.AllowOverBudget}
	listCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	live, err := r.Core.Inventory(listCtx)
	cancel()
	if err != nil {
		live = nil
		report.Warnings = append(report.Warnings, "内核清单不可用，仅显示最近的观测记录。")
	} else {
		report.Online = true
		report.Groups = r.ExitGroups(live)
	}
	past, err := store.ReadOnlySnapshot()
	if err != nil {
		report.Warnings = append(report.Warnings, "测速账本不可读，暂时不能补测。")
	} else {
		remaining := max(int64(0), cfg.Speed.MonthlyBytes-past.UsedBytes)
		report.Remaining = &remaining
	}
	now := time.Now().UTC()
	report.GeneratedAt = now
	scores, err := store.Scores(ctx, now.Add(-history.ScoreRetention), now)
	if err != nil {
		return errors.New("无法读取出口观测记录")
	}
	if err := store.LoadDownloadEntries(ctx, past.Samples); err != nil {
		report.Warnings = append(report.Warnings, "无法读取测速接入 IP，仍可查看出口观测。")
	}
	regions := locateEntries(cfg, scores.Events, past.Samples)
	nodes, changes := mapExitRows(report.Groups, live, scores.Events, past.Samples, now, regions)
	report.Nodes = nodes
	saved, err := store.ExitChanges(ctx, "")
	if err != nil {
		return errors.New("无法读取出口变更记录")
	}
	if o.event != "" {
		linked, err := store.ExitChanges(ctx, o.event)
		if err != nil {
			return errors.New("无法读取指定出口变更")
		}
		saved = append(saved, linked...)
	}
	report.Changes = mergeExitChanges(saved, changes, o.event)
	return json.NewEncoder(out).Encode(report)
}

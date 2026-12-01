package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/policy"
)

const mapDecisionPresentationLimit = 100

type MapContext struct {
	GeneratedAt   time.Time         `json:"generatedAt"`
	Range         string            `json:"range"`
	Period        MapContextPeriod  `json:"period"`
	Routing       MapContextRouting `json:"routing"`
	ManagedRoutes []MapManagedRoute `json:"managedRoutes"`
	Decisions     MapDecisionSet    `json:"decisions"`
	Missing       []MapMissing      `json:"missing"`
}

type MapContextPeriod struct {
	Start *time.Time `json:"start"`
	End   *time.Time `json:"end"`
}

type MapContextRouting struct {
	Destinations []MapRoutingDestination `json:"destinations"`
	Source       string                  `json:"source"`
}

type MapRoutingDestination struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	GroupType  string `json:"groupType,omitempty"`
	Selectable bool   `json:"selectable"`
}

type MapManagedRoute struct {
	Group     string        `json:"group"`
	Chain     string        `json:"chain,omitempty"`
	Mode      string        `json:"mode"`
	Current   MapCurrent    `json:"current"`
	Benchmark *MapBenchmark `json:"benchmark,omitempty"`
}

type MapCurrent struct {
	Node     string `json:"node,omitempty"`
	Provider string `json:"provider,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Verified *bool  `json:"verified,omitempty"`
}

type MapBenchmark struct {
	Profile     string     `json:"profile"`
	Streams     int        `json:"streams"`
	MedianMbps  *float64   `json:"medianMbps,omitempty"`
	BandwidthAt *time.Time `json:"bandwidthAt,omitempty"`
	SampleCount int        `json:"sampleCount"`
	HTTPDelayMS *int       `json:"httpDelayMs,omitempty"`
	MeasuredAt  *time.Time `json:"measuredAt,omitempty"`
}

type MapDecisionSet struct {
	PresentationCount            int                `json:"presentationCount"`
	RetainedCount                int                `json:"retainedCount"`
	RetainedAutomaticSwitchCount int                `json:"retainedAutomaticSwitchCount"`
	Truncated                    bool               `json:"truncated"`
	Items                        []MapDecisionEvent `json:"items"`
}

type MapDecisionEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Group     string    `json:"group"`
	Source    string    `json:"source"`
	Action    string    `json:"action"`
	Before    string    `json:"before,omitempty"`
	After     string    `json:"after,omitempty"`
	Trigger   string    `json:"trigger,omitempty"`
	Reason    string    `json:"reason,omitempty"`
}

type MapMissing struct {
	Scope   string `json:"scope"`
	Group   string `json:"group,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

func writeMapContext(ctx context.Context, out io.Writer, path, selectedRange, selectedGroup string, now time.Time) error {
	result, err := buildMapContext(ctx, path, selectedRange, selectedGroup, now)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func buildMapContext(ctx context.Context, path, selectedRange, selectedGroup string, now time.Time) (MapContext, error) {
	if now.IsZero() {
		now = time.Now()
	}
	period, err := mapContextPeriod(selectedRange, now)
	if err != nil {
		return MapContext{}, err
	}
	cfg, err := config.LoadGuard(path)
	if errors.Is(err, os.ErrNotExist) {
		return MapContext{}, fmt.Errorf("找不到 guard 配置，可先运行 mihomo-guard init（%w）", os.ErrNotExist)
	}
	if err != nil {
		return MapContext{}, errors.New("无法读取 guard 配置，请检查所选 YAML 的格式和配置项")
	}
	result := MapContext{
		GeneratedAt: now.UTC(), Range: selectedRange, Period: period,
		Routing:       MapContextRouting{Destinations: make([]MapRoutingDestination, 0)},
		ManagedRoutes: make([]MapManagedRoute, 0, len(cfg.Groups)),
		Decisions:     MapDecisionSet{Items: make([]MapDecisionEvent, 0)},
		Missing:       make([]MapMissing, 0),
	}
	addMissing := func(missing MapMissing) {
		for _, item := range result.Missing {
			if item.Scope == missing.Scope && item.Group == missing.Group && item.Code == missing.Code {
				return
			}
		}
		result.Missing = append(result.Missing, missing)
	}

	configured := make(map[string]config.Group, len(cfg.Groups))
	for _, group := range cfg.Groups {
		configured[group.Name] = group
		mode := group.Mode
		if mode == "" {
			mode = config.GroupModeChain
		}
		result.ManagedRoutes = append(result.ManagedRoutes, MapManagedRoute{
			Group: group.Name, Chain: group.Chain, Mode: mode,
		})
	}
	if selectedGroup != "" {
		if _, ok := configured[selectedGroup]; !ok {
			addMissing(MapMissing{Scope: "attribution", Group: selectedGroup, Code: "group-not-found",
				Message: "请求的组不是 guard 配置中的精确纳管组。"})
		}
	}

	coreFile, coreErr := config.ReadCoreFile(cfg.Mihomo.ConfigPath)
	if coreErr == nil && cfg.Mihomo.Secret == "" {
		cfg.Mihomo.Secret = coreFile.Secret
	}

	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	snapshot, snapshotErr := store.ReadOnlySnapshot()
	if snapshotErr != nil {
		addMissing(MapMissing{Scope: "benchmark", Code: "ledger-unavailable",
			Message: "无法读取测速账本，当前线路仍可从在线内核识别。"})
	}

	client := mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret)
	proxyContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	inventory, inventoryErr := client.Inventory(proxyContext)
	cancel()
	if inventoryErr != nil {
		// Provider metadata can be unavailable while /proxies still serves groups.
		groupContext, groupCancel := context.WithTimeout(ctx, time.Second)
		inventory, inventoryErr = client.Proxies(groupContext)
		groupCancel()
		if inventoryErr == nil {
			addMissing(MapMissing{Scope: "attribution", Code: "provider-inventory-unavailable",
				Message: "当前组可读取，部分 provider 节点归属暂不可用。"})
		}
	}
	groupTypes := make(map[string]string)
	if inventoryErr != nil {
		if coreErr == nil {
			result.Routing.Source = "config"
			for _, g := range coreFile.Groups {
				groupTypes[g.Name] = g.Type
			}
		} else {
			addMissing(MapMissing{Scope: "routing", Code: "core-config-unavailable",
				Message: "在线组清单与本地路由配置均不可用。"})
		}
		addMissing(MapMissing{Scope: "attribution", Code: "controller-unavailable",
			Message: "无法读取 Mihomo 当前代理状态；离线决策记录仍然可用。"})
		for _, group := range result.ManagedRoutes {
			addMissing(MapMissing{Scope: "benchmark", Group: group.Group, Code: "current-unavailable",
				Message: "当前成员未核实，不能选择可比较的测速历史。"})
		}
	} else {
		result.Routing.Source = "controller"
		for name, p := range inventory {
			if p.All != nil {
				groupTypes[name] = p.Type
			}
		}
		for index := range result.ManagedRoutes {
			group := &result.ManagedRoutes[index]
			attachMapCurrent(group, inventory, snapshot, snapshotErr, cfg, addMissing)
		}
	}
	result.Routing.Destinations = mapRoutingDestinations(groupTypes, cfg.Mihomo.TestGroup)

	if selectedRange != "live" {
		attachMapDecisions(ctx, &result, store, configured, selectedGroup, addMissing)
	}
	return result, nil
}

func mapContextPeriod(selectedRange string, now time.Time) (MapContextPeriod, error) {
	if now.IsZero() {
		now = time.Now()
	}
	switch selectedRange {
	case "live":
		return MapContextPeriod{}, nil
	case "day", "week", "month":
	default:
		return MapContextPeriod{}, errors.New("--range must be live, day, week or month")
	}
	local := now.In(time.Local)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	if selectedRange == "week" {
		daysSinceMonday := (int(start.Weekday()) + 6) % 7
		start = start.AddDate(0, 0, -daysSinceMonday)
	} else if selectedRange == "month" {
		start = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, local.Location())
	}
	end := local
	return MapContextPeriod{Start: &start, End: &end}, nil
}

func mapRoutingDestinations(groupTypes map[string]string, testGroup string) []MapRoutingDestination {
	rows := []MapRoutingDestination{{ID: "DIRECT", Name: "DIRECT", Kind: "direct"}}
	for name, typ := range groupTypes {
		if name == "" || name == testGroup || name == "DIRECT" {
			continue
		}
		rows = append(rows, MapRoutingDestination{
			ID: name, Name: name, Kind: "group", GroupType: typ,
			Selectable: strings.EqualFold(typ, "select") || strings.EqualFold(typ, "selector"),
		})
	}
	slices.SortFunc(rows[1:], func(left, right MapRoutingDestination) int { return strings.Compare(left.ID, right.ID) })
	return rows
}

func attachMapCurrent(route *MapManagedRoute, inventory map[string]model.Proxy, snapshot history.Snapshot, snapshotErr error,
	cfg config.Config, addMissing func(MapMissing)) {
	group, ok := inventory[route.Group]
	if !ok {
		route.Current.Verified = mapBool(false)
		addMissing(MapMissing{Scope: "attribution", Group: route.Group, Code: "group-not-found",
			Message: "在线内核中没有这个精确组名。"})
		return
	}
	if group.Now == "" {
		route.Current.Verified = mapBool(false)
		addMissing(MapMissing{Scope: "attribution", Group: route.Group, Code: "current-node-missing",
			Message: "在线组没有报告当前成员。"})
		return
	}
	route.Current.Node = group.Now
	node, ok := inventory[group.Now]
	if !ok || node.Type == "Ambiguous" {
		route.Current.Verified = mapBool(false)
		addMissing(MapMissing{Scope: "attribution", Group: route.Group, Code: "current-node-unverified",
			Message: "内核报告了当前成员，但无法将其唯一归属到一个节点。"})
		return
	}
	route.Current.Verified = mapBool(true)
	route.Current.Provider = node.Provider
	if node.All != nil {
		addMissing(MapMissing{Scope: "benchmark", Group: route.Group, Code: "current-node-not-physical",
			Message: "当前成员仍是嵌套组，不能与物理节点测速历史精确比较。"})
		return
	}
	route.Current.Scope = "front"
	if node.Dialer != "" {
		route.Current.Scope = "chain:" + group.Now
	}
	profile := cfg.DownloadProfile(1, cfg.Speed.ConfirmBytes)
	route.Benchmark = &MapBenchmark{Profile: profile.Target, Streams: 1}
	if snapshotErr != nil {
		return
	}
	seed := model.Sample{Node: group.Now, Provider: node.Provider, Scope: route.Current.Scope, Kind: "confirm", Profile: profile}
	median, count := policy.BaselineEvidence(seed, snapshot.Samples)
	route.Benchmark.SampleCount = count
	if count > 0 {
		route.Benchmark.MedianMbps = &median
	}
	var latestLatency model.Sample
	for _, sample := range snapshot.Samples {
		if !policy.Comparable(seed, sample) {
			continue
		}
		if _, known := sample.ProbeLatency(); known && (latestLatency.At.IsZero() || sample.At.After(latestLatency.At)) {
			latestLatency = sample
		}
		if sample.Kind != "quick" && policy.HasBandwidth(sample) {
			if route.Benchmark.BandwidthAt == nil || sample.At.After(*route.Benchmark.BandwidthAt) {
				at := sample.At.UTC()
				route.Benchmark.BandwidthAt = &at
			}
		}
	}
	if !latestLatency.At.IsZero() {
		delay, _ := latestLatency.ProbeLatency()
		at := latestLatency.At.UTC()
		route.Benchmark.HTTPDelayMS = &delay
		route.Benchmark.MeasuredAt = &at
	}
	if count == 0 {
		addMissing(MapMissing{Scope: "benchmark", Group: route.Group, Code: "no-comparable-daemon-samples",
			Message: "没有同节点、provider、scope 和单流 profile 的 daemon 带宽样本。"})
	}
}

func attachMapDecisions(ctx context.Context, result *MapContext, store *history.Store,
	configured map[string]config.Group, selectedGroup string, addMissing func(MapMissing)) {
	if selectedGroup != "" {
		if _, ok := configured[selectedGroup]; !ok {
			return
		}
	}
	decisionContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	retained, err := store.DecisionsBetween(decisionContext, *result.Period.Start, *result.Period.End)
	if err != nil {
		addMissing(MapMissing{Scope: "decisions", Group: selectedGroup, Code: "journal-unavailable",
			Message: "无法读取线路决策 journal。"})
		return
	}
	if retained == nil {
		addMissing(MapMissing{Scope: "decisions", Group: selectedGroup, Code: "journal-not-found",
			Message: "尚未建立线路决策 journal。"})
		return
	}
	filtered := make([]history.Decision, 0)
	for _, decision := range retained {
		if selectedGroup != "" {
			if decision.Group != selectedGroup {
				continue
			}
		} else if _, ok := configured[decision.Group]; !ok {
			continue
		}
		filtered = append(filtered, decision)
		if decision.Source == "daemon" && decision.Action == "switched" && decision.Before != decision.After {
			result.Decisions.RetainedAutomaticSwitchCount++
		}
	}
	result.Decisions.RetainedCount = len(filtered)
	limit := min(len(filtered), mapDecisionPresentationLimit)
	result.Decisions.Items = make([]MapDecisionEvent, 0, limit)
	for _, decision := range filtered[:limit] {
		result.Decisions.Items = append(result.Decisions.Items, MapDecisionEvent{
			Timestamp: decision.At, Group: decision.Group, Source: decision.Source, Action: decision.Action,
			Before: decision.Before, After: decision.After, Trigger: decision.Trigger, Reason: decision.Reason,
		})
	}
	result.Decisions.PresentationCount = len(result.Decisions.Items)
	result.Decisions.Truncated = len(filtered) > limit
	if len(filtered) == 0 {
		addMissing(MapMissing{Scope: "decisions", Group: selectedGroup, Code: "no-retained-decisions-in-range",
			Message: "所选时间范围内没有保留的线路决策。"})
	}
}

func mapBool(value bool) *bool { return &value }

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

type DashboardSnapshot struct {
	Monitor          *monitorSnapshot   `json:"monitor,omitempty"`
	BudgetBytes      int64              `json:"budgetBytes"`
	AllowOverBudget  bool               `json:"allowOverBudget,omitempty"`
	UsedBytes        int64              `json:"usedBytes"` // Includes pending reservations.
	PendingBytes     int64              `json:"pendingBytes"`
	CycleStart       time.Time          `json:"cycleStart"`
	CycleEnd         time.Time          `json:"cycleEnd"`
	LastSweep        *time.Time         `json:"lastSweep"`
	Samples          []LedgerSample     `json:"samples"`
	Groups           []LedgerGroup      `json:"groups"`
	Decisions        []history.Decision `json:"decisions"`
	SelectedDecision *history.Decision  `json:"selectedDecision,omitempty"`
	DecisionWarning  string             `json:"decisionWarning,omitempty"`
	EgressWarning    string             `json:"egressWarning,omitempty"`
}

type LedgerSample struct {
	Entries        []entryLocation `json:"entries,omitempty"`
	Time           time.Time       `json:"time"`
	Node           string          `json:"node"`
	Provider       string          `json:"provider"`
	Scope          string          `json:"scope"`
	Kind           string          `json:"kind"`
	Mbps           float64         `json:"mbps"`
	LatencyMS      int             `json:"latencyMS"`
	Bytes          int64           `json:"bytes"`
	Attempts       int             `json:"attempts"`
	Failures       int             `json:"failures"`
	Error          string          `json:"error"`
	Streams        int             `json:"streams"`
	RequestedBytes int64           `json:"requestedBytes"`
	Target         string          `json:"target"`
}

type LedgerGroup struct {
	IPAffinity              string                           `json:"ipAffinity,omitempty"`
	IPAffinityMaxAgeSeconds float64                          `json:"ipAffinityMaxAgeSeconds,omitempty"`
	Control                 *history.Control                 `json:"control,omitempty"`
	FollowGroup             string                           `json:"followGroup,omitempty"`
	Exclude                 string                           `json:"excludeRegex,omitempty"`
	ProbeOnly               bool                             `json:"probeOnly,omitempty"`
	ManualBandwidthPct      float64                          `json:"manualBandwidthPct,omitempty"`
	ManualLatencyPct        float64                          `json:"manualLatencyPct,omitempty"`
	Name                    string                           `json:"name"`
	Chain                   string                           `json:"chain"`
	Configured              bool                             `json:"configured"` // Backward-compatible managed-group flag.
	Role                    string                           `json:"role"`       // managed, follower or observed.
	Node                    string                           `json:"node"`       // Last recorded selection, as of LastSeen.
	Since                   *time.Time                       `json:"since"`
	LastSeen                *time.Time                       `json:"lastSeen"`
	GuardSelected           bool                             `json:"guardSelected"`
	LongestNode             string                           `json:"longestNode"`
	LongestSeconds          float64                          `json:"longestSeconds"`
	Egress                  *dashboardReading                `json:"egress,omitempty"`
	LongestEgress           *dashboardReading                `json:"longestEgress,omitempty"`
	ExpectedCountry         string                           `json:"expectedCountry,omitempty"`
	MemberGoogle            *history.GoogleRegionObservation `json:"memberGoogle,omitempty"`
	FinalGoogle             *history.GoogleRegionObservation `json:"finalGoogle,omitempty"`
}

func writeDashboardHistory(out io.Writer, path string) error {
	return writeDashboardHistoryForDecision(out, path, "")
}

func writeDashboardHistoryForDecision(out io.Writer, path, decisionID string) error {
	cfg, err := config.LoadGuard(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("找不到 guard 配置，可选择已有 YAML，或先运行 mihomo-guard init（%w）", os.ErrNotExist)
	}
	if err != nil {
		return errors.New("无法读取 guard 配置，请检查所选 YAML 的格式和配置项")
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	past, err := store.ReadOnlySnapshot()
	if err != nil {
		return errors.New("无法读取测速账本或线路选用记录，请检查 history.file 及其 .selections.json 文件的权限和格式")
	}
	exitContext, cancelExits := context.WithTimeout(context.Background(), 2*time.Second)
	exits, exitErr := store.LatestExits(exitContext)
	entryErr := store.LoadTraceEntries(exitContext, exits)
	cancelExits()
	result := DashboardSnapshot{
		BudgetBytes: cfg.Speed.MonthlyBytes, AllowOverBudget: cfg.Speed.AllowOverBudget,
		UsedBytes: past.UsedBytes, PendingBytes: past.PendingBytes,
		CycleStart: past.CycleStart, CycleEnd: past.CycleStart.AddDate(0, 1, 0),
		Samples:   make([]LedgerSample, 0, len(past.Samples)),
		Groups:    dashboardGroups(cfg, past.Selections, exits),
		Decisions: make([]history.Decision, 0),
	}
	if exitErr != nil {
		result.EgressWarning = "无法读取出口观测记录，测速与线路选用历史仍可正常查看。"
	} else if entryErr != nil {
		result.EgressWarning = "无法读取出口探测的接入 IP。"
	}
	controls, controlErr := store.Controls()
	if controlErr != nil {
		result.DecisionWarning = "读取自动选线保护状态失败。"
	} else {
		for i, g := range cfg.Groups {
			c := controls[g.Name]
			if c != (history.Control{}) {
				c.ManualNode, c.Node = dashboardLabel(c.ManualNode), dashboardLabel(c.Node)
				result.Groups[i].Control = &c
			}
		}
	}
	if len(cfg.Selection.GoogleCountry) != 0 {
		watches, watchErr := store.CountryWatches()
		if watchErr != nil {
			result.EgressWarning += "无法读取 Google 地区巡检记录。"
		} else {
			dashboardCountryWatches(cfg, result.Groups, past.Selections, watches)
		}
	}
	result.Monitor = dashboardMonitor(cfg, store, past, time.Now(), result.Groups)
	if !past.LastSweep.IsZero() {
		result.LastSweep = &past.LastSweep
	}
	entryCtx, cancelEntries := context.WithTimeout(context.Background(), 2*time.Second)
	if err := store.LoadDownloadEntries(entryCtx, past.Samples); err != nil {
		result.EgressWarning += "无法读取测速接入 IP。"
	}
	cancelEntries()
	var readings []*dashboardReading
	for _, group := range result.Groups {
		readings = append(readings, group.Egress, group.LongestEgress)
	}
	regions := locateEntries(cfg, nil, past.Samples, readings...)
	for _, sample := range past.Samples {
		result.Samples = append(result.Samples, dashboardSample(sample, regions))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	decisions, decisionErr := store.RecentDecisions(ctx, 60)
	if decisionErr != nil {
		result.DecisionWarning = "无法读取线路决策记录，测速与选用历史仍可正常查看。"
	} else if decisions != nil {
		result.Decisions = decisions
	}
	if decisionID != "" {
		selected, err := store.DecisionByID(ctx, decisionID)
		switch {
		case err == nil:
			result.SelectedDecision = &selected
		case errors.Is(err, history.ErrDecisionNotFound):
			result.DecisionWarning = "这条通知对应的线路决策已过期或不存在。"
		default:
			result.DecisionWarning = "无法读取这条通知对应的线路决策，测速与选用历史仍可正常查看。"
		}
	}
	return json.NewEncoder(out).Encode(result)
}

func dashboardSample(s model.Sample, regions map[string]string) LedgerSample {
	row := LedgerSample{
		Entries: downloadEntries(s, regions),
		Time:    s.At, Node: dashboardLabel(s.Node), Provider: dashboardLabel(s.Provider),
		Scope: dashboardLabel(s.Scope), Kind: dashboardLabel(s.Kind),
		Mbps: s.Mbps, LatencyMS: s.LatencyMS, Bytes: s.Bytes, Attempts: s.Attempts, Failures: s.Failures,
		Streams: s.Profile.Streams, RequestedBytes: s.Profile.TotalBytes, Target: s.Profile.Target,
	}
	if s.Error != "" {
		row.Error = "failed"
		// A stored provider probe status is safe to show. Raw transport errors
		// can contain the full request URL, credentials and local paths.
		if code, ok := strings.CutPrefix(s.Error, "204 probe: HTTP "); ok && len(code) == 3 {
			if status, err := strconv.Atoi(code); err == nil && status >= 100 && status <= 599 {
				row.Error = "HTTP " + code
			}
		}
	}
	return row
}

type exitIdentity struct{ group, chain, node string }

const (
	dashboardRoleManaged  = "managed"
	dashboardRoleFollower = "follower"
	dashboardRoleObserved = "observed"
)

func dashboardGroups(cfg config.Config, selections map[string]history.SelectionTenure, exits []history.ExitObservation) []LedgerGroup {
	rows := make([]LedgerGroup, 0, len(cfg.Groups))
	included := make(map[string]bool, len(cfg.Groups))
	byIdentity := make(map[exitIdentity]history.ExitObservation, len(exits))
	for _, observation := range exits {
		byIdentity[exitIdentity{observation.Group, observation.Chain, observation.Node}] = observation
	}
	for _, g := range cfg.Groups {
		included[g.Name] = true
		row := dashboardGroup(g.Name, g.Chain, dashboardRoleManaged, selections[g.Name], byIdentity)
		row.ExpectedCountry = g.GoogleCountry
		if anchor := g.AffinityGroup(); anchor != "" {
			row.IPAffinity = dashboardLabel(anchor)
			row.IPAffinityMaxAgeSeconds = cfg.Selection.IPAffinityMaxAge.Seconds()
		}
		row.FollowGroup = dashboardLabel(cfg.Selection.Follower(g))
		row.Exclude = g.Exclude
		row.ProbeOnly = row.Node != "" && g.Excluded(selections[g.Name].Node)
		row.ManualBandwidthPct = cfg.Selection.ManualBandwidthPct
		row.ManualLatencyPct = cfg.Selection.ManualLatencyPct
		rows = append(rows, row)
	}
	followers := make(map[string]bool)
	for _, group := range cfg.Groups {
		follower := cfg.Selection.Follower(group)
		if follower != "" && !included[follower] {
			followers[follower] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(followers)) {
		included[name] = true
		rows = append(rows, dashboardGroup(name, "", dashboardRoleFollower, selections[name], byIdentity))
	}
	for _, name := range slices.Sorted(maps.Keys(selections)) {
		if !included[name] {
			rows = append(rows, dashboardGroup(name, "", dashboardRoleObserved, selections[name], byIdentity))
		}
	}
	return rows
}

// The first rows are managed groups in config order. Match the unredacted
// identities and tenure, never a sanitized display name or an earlier stint.
func dashboardCountryWatches(cfg config.Config, rows []LedgerGroup, selections map[string]history.SelectionTenure, watches map[string]history.CountryWatch) {
	for i, group := range cfg.Groups {
		tenure := selections[group.Name]
		if group.GoogleCountry == "" || tenure.Node == "" {
			continue
		}
		current := func(chain string) *history.GoogleRegionObservation {
			w := watches[history.CountryWatchKey(group.Name, chain)]
			if w.Node != tenure.Node || w.Expected != group.GoogleCountry ||
				w.Google.At.Before(tenure.Since) && w.ConfirmedAt.Before(tenure.Since) {
				return nil
			}
			return &w.Google
		}
		rows[i].MemberGoogle = current("")
		if group.Chain != "" {
			rows[i].FinalGoogle = current(group.Chain)
		}
	}
}

func dashboardGroup(name, chain, role string, tenure history.SelectionTenure, exits map[exitIdentity]history.ExitObservation) LedgerGroup {
	row := LedgerGroup{Name: dashboardLabel(name), Chain: dashboardLabel(chain), Configured: role == dashboardRoleManaged, Role: role}
	if tenure.Node == "" {
		return row
	}
	row.Node, row.Since, row.LastSeen = dashboardLabel(tenure.Node), &tenure.Since, &tenure.LastSeen
	if observation, ok := exits[exitIdentity{name, chain, tenure.Node}]; ok {
		row.Egress = dashboardExit(observation)
	}
	row.GuardSelected = tenure.GuardSelected
	var longest time.Duration
	var longestNode string
	for node, span := range tenure.Longest {
		if span > longest || span > 0 && span == longest && node < longestNode {
			longestNode, longest = node, span
		}
	}
	row.LongestNode, row.LongestSeconds = dashboardLabel(longestNode), longest.Seconds()
	if observation, ok := exits[exitIdentity{name, chain, longestNode}]; ok {
		row.LongestEgress = dashboardExit(observation)
	}
	return row
}

type dashboardReading struct {
	history.ExitObservation
	Entry *entryLocation `json:"entry,omitempty"`
}

func dashboardExit(observation history.ExitObservation) *dashboardReading {
	observation.Group = dashboardLabel(observation.Group)
	observation.Chain = dashboardLabel(observation.Chain)
	observation.Node = dashboardLabel(observation.Node)
	reading := &dashboardReading{ExitObservation: observation}
	if ip := model.PublicPeerIP(observation.EntryIP); observation.Chain == "" && ip != "" {
		reading.Entry = &entryLocation{IP: ip, Streams: 1}
	}
	return reading
}

// Names are operator- or provider-supplied. Keep a joinable identifier even
// when a label contains a subscription URL or an absolute file path.
func dashboardLabel(label string) string {
	value := strings.TrimSpace(strings.TrimPrefix(label, "chain:"))
	if strings.Contains(value, "://") || strings.HasPrefix(value, "/") || strings.HasPrefix(value, "~/") {
		digest := sha256.Sum256([]byte(label))
		return fmt.Sprintf("私有地址 · %x", digest[:8])
	}
	return label
}

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/notify"
	"github.com/lonelygo/mi-guard/internal/probe"
)

const mapActionSchema = "map-action/v1"

type mapActionOptions struct {
	op, group, node, token string
}

type mapActionError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable,omitempty"`
}

type mapActionFollower struct {
	Group      string  `json:"group"`
	Type       string  `json:"type"`
	Current    *string `json:"current,omitempty"`
	Selectable bool    `json:"selectable"`
}

type mapActionPlan struct {
	Schema            string             `json:"schema"`
	Op                string             `json:"op"`
	Query             string             `json:"query"`
	Group             string             `json:"group"`
	Chain             string             `json:"chain,omitempty"`
	Type              string             `json:"type"`
	Current           *string            `json:"current,omitempty"`
	Nodes             []string           `json:"nodes"`
	SelectableNodes   []string           `json:"selectableNodes"`
	Follower          *mapActionFollower `json:"follower,omitempty"`
	QuickBytes        int64              `json:"quickBytes"`
	BenchStreams      int                `json:"benchStreams"`
	BytesPerStream    int64              `json:"bytesPerStream"`
	GroupBytes        int64              `json:"groupBytes"`
	RemainingBytes    *int64             `json:"remainingBytes,omitempty"`
	AllowOverBudget   bool               `json:"allowOverBudget,omitempty"`
	GoogleCountry     string             `json:"googleCountry,omitempty"`
	CountryReserve    int64              `json:"countryReserve,omitempty"`
	MeasurementNotice string             `json:"measurementNotice,omitempty"`
	SelectionNotice   string             `json:"selectionNotice,omitempty"`
	Token             string             `json:"token"`
	Error             *mapActionError    `json:"error,omitempty"`
}

type mapActionProgress struct {
	Schema    string `json:"schema"`
	Event     string `json:"event"`
	Op        string `json:"op"`
	Phase     string `json:"phase,omitempty"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
	Node      string `json:"node,omitempty"`
}

type mapActionSample struct {
	Node      string          `json:"node"`
	Mbps      *float64        `json:"mbps,omitempty"`
	LatencyMS *int            `json:"latencyMS,omitempty"`
	Bytes     int64           `json:"bytes"`
	Error     *mapActionError `json:"error,omitempty"`
}

type mapActionSelection struct {
	Group  string  `json:"group"`
	Before *string `json:"before,omitempty"`
	After  *string `json:"after,omitempty"`
	Action string  `json:"action"`
	Reason *string `json:"reason,omitempty"`
}

type mapActionResult struct {
	Schema     string               `json:"schema"`
	Event      string               `json:"event"`
	Op         string               `json:"op"`
	Group      string               `json:"group"`
	Status     string               `json:"status"`
	Samples    []mapActionSample    `json:"samples"`
	Selections []mapActionSelection `json:"selections"`
	Error      *mapActionError      `json:"error,omitempty"`
}

type preparedMapAction struct {
	plan               mapActionPlan
	runner             *guard.Runner
	selectionWiringErr error
}

type mapActionCommandError struct{ result mapActionError }

func (e mapActionCommandError) Error() string { return e.result.Message }

func runMapAction(ctx context.Context, out io.Writer, path string, options mapActionOptions) error {
	options.op = strings.ToLower(strings.TrimSpace(options.op))
	if options.op == "" {
		options.op = "plan"
	}
	if !slices.Contains([]string{"plan", "quick", "bench", "select"}, options.op) {
		return writeMapActionPlanError(out, options.group, "invalid-operation", "--op must be plan, quick, bench or select", false)
	}
	prepared, actionErr := prepareMapAction(ctx, path, options.group)
	if actionErr != nil {
		if options.op != "plan" {
			if errors.Is(ctx.Err(), context.Canceled) {
				return writeMapActionResultError(out, options.op, options.group, "cancelled",
					&mapActionError{Code: "cancelled", Message: "map action cancelled", Retryable: true})
			}
			return writeMapActionResultError(out, options.op, options.group, "failed", actionErr)
		}
		return writeMapActionPlanError(out, options.group, actionErr.Code, actionErr.Message, actionErr.Retryable)
	}
	if options.op == "plan" {
		return json.NewEncoder(out).Encode(prepared.plan)
	}
	encoder := json.NewEncoder(out)
	result := mapActionResult{
		Schema: mapActionSchema, Event: "result", Op: options.op, Group: prepared.plan.Group,
		Samples: make([]mapActionSample, 0), Selections: make([]mapActionSelection, 0),
	}
	finish := func(status string, actionErr *mapActionError) error {
		result.Status, result.Error = status, actionErr
		if err := encoder.Encode(result); err != nil {
			return err
		}
		if status == "completed" || status == "cancelled" {
			return nil
		}
		if actionErr == nil {
			actionErr = &mapActionError{Code: status, Message: "map action " + status}
		}
		return mapActionCommandError{result: *actionErr}
	}
	if options.token == "" {
		return finish("failed", &mapActionError{Code: "preview-required", Message: "execute --op plan first and pass its token"})
	}
	if subtle.ConstantTimeCompare([]byte(options.token), []byte(prepared.plan.Token)) != 1 {
		return finish("stale", &mapActionError{Code: "stale-preview", Message: "live state, configuration, candidates or measurement profile changed; preview again", Retryable: true})
	}

	switch options.op {
	case "quick", "bench":
		if prepared.plan.MeasurementNotice != "" {
			return finish("failed", &mapActionError{Code: "measurement-unavailable", Message: prepared.plan.MeasurementNotice, Retryable: true})
		}
		nodes, limit, pickErr := mapActionMeasureScope(prepared, options)
		if pickErr != nil {
			return finish("failed", pickErr)
		}
		cost, ok := checkedMultiply(limit, int64(len(nodes)))
		if !ok {
			return finish("failed", &mapActionError{Code: "cost-overflow", Message: "planned download cost does not fit in int64"})
		}
		if prepared.plan.RemainingBytes == nil {
			return finish("failed", &mapActionError{Code: "quota-unavailable", Message: "cannot verify the download ledger", Retryable: true})
		}
		if !prepared.plan.AllowOverBudget && cost > *prepared.plan.RemainingBytes {
			return finish("failed", &mapActionError{Code: "insufficient-quota", Message: fmt.Sprintf("need %d bytes, %d bytes remain", cost, *prepared.plan.RemainingBytes)})
		}
		measurementRunner := mapActionMeasurementRunner(prepared.runner, options.op)
		measured, scanErr := measurementRunner.ScanWithProgress(ctx, nodes, "bench", limit, func(progress guard.ScanProgress) {
			_ = encoder.Encode(mapActionProgress{Schema: mapActionSchema, Event: "progress", Op: options.op,
				Phase: mapActionProgressPhase(progress), Completed: progress.Completed, Total: progress.Total, Node: progress.Node})
		})
		for _, sample := range measured {
			result.Samples = append(result.Samples, encodeMapActionSample(sample))
		}
		latencyErr := prepared.runner.RecordGroupLatencies(ctx, prepared.plan.Group, measured)
		scanErr = errors.Join(scanErr, latencyErr)
		if scanErr == nil {
			failed := 0
			for _, sample := range result.Samples {
				if sample.Error != nil {
					failed++
				}
			}
			if failed > 0 {
				status := "partial"
				if failed == len(result.Samples) {
					status = "failed"
				}
				return finish(status, &mapActionError{Code: "measurement-failed", Message: fmt.Sprintf("%d of %d measurements failed", failed, len(result.Samples)), Retryable: true})
			}
			return finish("completed", nil)
		}
		if errors.Is(scanErr, context.Canceled) {
			return finish("cancelled", &mapActionError{Code: "cancelled", Message: "map action cancelled", Retryable: true})
		}
		status := "failed"
		if len(result.Samples) > 0 {
			status = "partial"
		}
		return finish(status, classifyMapActionError(scanErr, "measurement-failed"))

	case "select":
		if prepared.plan.SelectionNotice != "" {
			return finish("failed", &mapActionError{Code: "selection-unavailable", Message: prepared.plan.SelectionNotice, Retryable: true})
		}
		if prepared.plan.Type != "Selector" {
			return finish("failed", &mapActionError{Code: "non-selector", Message: fmt.Sprintf("group is %s and cannot be selected manually", prepared.plan.Type)})
		}
		if prepared.selectionWiringErr != nil {
			return finish("failed", &mapActionError{Code: "wiring-invalid", Message: "target selector or chain wiring does not match the serving configuration"})
		}
		if options.node == "" {
			return finish("failed", &mapActionError{Code: "node-required", Message: "--node is required for select"})
		}
		if !slices.Contains(prepared.plan.SelectableNodes, options.node) {
			return finish("failed", &mapActionError{Code: "node-not-selectable", Message: "node is not a direct selectable member of the exact group"})
		}
		request := guard.ManualSelectionRequest{Group: prepared.plan.Query, Node: options.node}
		if prepared.plan.Current != nil {
			request.ExpectedCurrent = *prepared.plan.Current
		}
		if follower := prepared.plan.Follower; follower != nil {
			request.Follower = &guard.ManualFollowerExpectation{Group: follower.Group, Type: follower.Type}
			if follower.Current != nil {
				request.Follower.Current = *follower.Current
			}
		}
		log := slog.New(slog.NewTextHandler(os.Stderr, nil))
		sender := notify.New(prepared.runner.Cfg.Notifications, path, log)
		defer sender.Close()
		prepared.runner.Notify, prepared.runner.NotifyEvent, prepared.runner.Log = sender.Send, sender.SendEvent, log
		prepared.runner.TryNotifyEvent = sender.TrySendEvent
		if err := encoder.Encode(mapActionProgress{Schema: mapActionSchema, Event: "progress", Op: options.op,
			Phase: "select", Completed: 0, Total: 1, Node: options.node}); err != nil {
			return err
		}
		selections, selectErr := prepared.runner.SelectNode(ctx, request)
		for _, selection := range selections {
			result.Selections = append(result.Selections, encodeMapActionSelection(selection))
		}
		if selectErr == nil {
			return finish("completed", nil)
		}
		if errors.Is(selectErr, context.Canceled) {
			return finish("cancelled", &mapActionError{Code: "cancelled", Message: "map action cancelled", Retryable: true})
		}
		status, code := "failed", "selection-failed"
		if len(result.Selections) > 0 && result.Selections[0].Action == "switched" {
			status = "partial"
		} else if errors.Is(selectErr, guard.ErrManualOverride) {
			status, code = "stale", "stale-preview"
		}
		return finish(status, classifyMapActionError(selectErr, code))
	}
	panic("unreachable")
}

func prepareMapAction(ctx context.Context, path, query string) (preparedMapAction, *mapActionError) {
	basePlan := mapActionPlan{Schema: mapActionSchema, Op: "plan", Query: query, Group: query,
		Nodes: make([]string, 0), SelectableNodes: make([]string, 0)}
	if query == "" {
		return preparedMapAction{}, &mapActionError{Code: "exact-group-required", Message: "-g/--group must name one exact live selector or configured chain alias"}
	}
	cfg, err := config.Load(path)
	if err != nil {
		return preparedMapAction{}, &mapActionError{Code: "config-invalid", Message: "cannot load guard configuration"}
	}
	basePlan.QuickBytes, basePlan.BenchStreams, basePlan.BytesPerStream = cfg.Speed.QuickBytes, cfg.Speed.BenchStreams, cfg.Speed.BenchBytesPerStream
	if query == cfg.Mihomo.TestGroup {
		return preparedMapAction{}, &mapActionError{Code: "test-group", Message: "the dedicated test selector cannot be a map action target"}
	}
	var managed config.Group
	configured := false
	for _, group := range cfg.Groups {
		if group.Name == query || group.Chain != "" && group.Chain == query {
			managed, configured = group, true
			break
		}
	}
	coreFile, coreFileErr := config.ReadCoreFile(cfg.Mihomo.ConfigPath)
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	runner := &guard.Runner{Cfg: cfg, Core: mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret), Store: store,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	inventory, err := runner.Core.Inventory(ctx)
	if err != nil {
		return preparedMapAction{}, &mapActionError{Code: "controller-unavailable", Message: "cannot read live Mihomo proxy inventory", Retryable: true}
	}
	if !configured {
		live, exists := inventory[query]
		if !exists || live.All == nil {
			return preparedMapAction{}, &mapActionError{Code: "group-not-found", Message: "group is not an exact live selector or configured chain alias"}
		}
		managed = config.Group{Name: query, Mode: config.GroupModeSelector}
	}
	basePlan.Group, basePlan.Chain = managed.Name, managed.Chain
	if managed.GoogleCountry != "" {
		basePlan.GoogleCountry = managed.GoogleCountry
		basePlan.CountryReserve = probe.GoogleCountryReadLimit
	}
	if managed.Name == cfg.Mihomo.TestGroup {
		return preparedMapAction{}, &mapActionError{Code: "test-group", Message: "the dedicated test selector cannot be a map action target"}
	}
	var selectionWiringErr error
	if configured {
		if coreFileErr != nil {
			selectionWiringErr = coreFileErr
		} else {
			selectionWiringErr = coreFile.CheckManaged([]config.Group{managed})
		}
	}
	front, ok := inventory[managed.Name]
	if !ok || front.All == nil {
		return preparedMapAction{}, &mapActionError{Code: "group-unavailable", Message: "exact managed group is missing from the live controller", Retryable: true}
	}
	basePlan.Type = front.Type
	if front.Now != "" {
		basePlan.Current = stringPointer(front.Now)
	}
	if front.Type == "Selector" {
		if front.Now == "" || front.Now == cfg.Mihomo.TestGroup || !slices.Contains(front.All, front.Now) {
			basePlan.SelectionNotice = "current selector member is missing or cannot be restored safely"
		} else if selectable, selectableErr := runner.SelectableNodes(ctx, managed); selectableErr != nil {
			basePlan.SelectionNotice = "cannot verify direct physical members for manual selection"
		} else {
			basePlan.SelectableNodes = selectable
			if len(selectable) == 0 {
				basePlan.SelectionNotice = "selector has no eligible direct physical members"
			}
		}
	}
	if selectionWiringErr != nil {
		basePlan.SelectionNotice = appendMapActionNotice(basePlan.SelectionNotice, "configured managed route wiring cannot be verified")
	}

	if coreFileErr != nil {
		basePlan.MeasurementNotice = "serving Mihomo configuration is unavailable; benchmark wiring cannot be verified"
	} else if benchErr := coreFile.CheckBench(cfg.Mihomo); benchErr != nil {
		basePlan.MeasurementNotice = "dedicated benchmark selector or listener is not safely wired"
	} else {
		target := guard.BenchTarget{Group: managed, Type: front.Type, Current: front.Now}
		expanded := guard.Runner{Cfg: cfg, Core: runner.Core}
		expanded.Cfg.Groups = slices.DeleteFunc(append([]config.Group(nil), cfg.Groups...), func(group config.Group) bool { return group.Name == managed.Name })
		nodes, candidateErr := expanded.BenchCandidates(ctx, target, false)
		if candidateErr != nil {
			basePlan.MeasurementNotice = "group has no physical members available through the dedicated benchmark selector"
		} else {
			if managed.Exclude != "" {
				exclude := regexp.MustCompile(managed.Exclude)
				nodes = slices.DeleteFunc(nodes, exclude.MatchString)
			}
			slices.Sort(nodes)
			basePlan.Nodes = nodes
			if len(nodes) == 0 {
				basePlan.MeasurementNotice = "group has no eligible benchmark candidates"
			}
		}
	}
	benchBytes, err := cfg.Speed.BenchTotalBytes()
	if err != nil {
		return preparedMapAction{}, &mapActionError{Code: "profile-invalid", Message: "manual benchmark profile is invalid"}
	}
	groupBytes, ok := checkedMultiply(benchBytes, int64(len(basePlan.Nodes)))
	if !ok {
		return preparedMapAction{}, &mapActionError{Code: "cost-overflow", Message: "planned group download cost does not fit in int64"}
	}
	basePlan.GroupBytes = groupBytes
	if followerName := cfg.Selection.Follower(managed); followerName != "" && followerName != cfg.Mihomo.TestGroup {
		follower, exists := inventory[followerName]
		basePlan.Follower = &mapActionFollower{Group: followerName}
		if exists && follower.All != nil {
			basePlan.Follower.Type = follower.Type
			basePlan.Follower.Selectable = follower.Type == "Selector"
			if follower.Now != "" {
				basePlan.Follower.Current = stringPointer(follower.Now)
			}
		}
	}
	basePlan.AllowOverBudget = cfg.Speed.AllowOverBudget
	snapshot, err := store.ReadOnlySnapshot()
	if err != nil {
		basePlan.MeasurementNotice = appendMapActionNotice(basePlan.MeasurementNotice, "download ledger is unavailable")
	} else {
		remaining := max(0, cfg.Speed.MonthlyBytes-snapshot.UsedBytes)
		basePlan.RemainingBytes = &remaining
	}
	guardBytes, err := os.ReadFile(path)
	if err != nil {
		return preparedMapAction{}, &mapActionError{Code: "config-invalid", Message: "cannot fingerprint guard configuration"}
	}
	coreBytes, _ := os.ReadFile(cfg.Mihomo.ConfigPath)
	keyHash := sha256.New()
	_, _ = keyHash.Write(guardBytes)
	_, _ = keyHash.Write([]byte{0})
	_, _ = keyHash.Write(coreBytes)
	_, _ = keyHash.Write([]byte{0})
	_, _ = keyHash.Write([]byte(cfg.Mihomo.Controller))
	_, _ = keyHash.Write([]byte{0})
	_, _ = keyHash.Write([]byte(cfg.Mihomo.Secret))
	key := keyHash.Sum(nil)
	tokenInput := basePlan
	tokenInput.Token, tokenInput.Error = "", nil
	tokenInput.RemainingBytes = nil
	encoded, _ := json.Marshal(tokenInput)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(encoded)
	basePlan.Token = hex.EncodeToString(mac.Sum(nil))
	return preparedMapAction{plan: basePlan, runner: runner, selectionWiringErr: selectionWiringErr}, nil
}

func mapActionMeasureScope(prepared preparedMapAction, options mapActionOptions) ([]string, int64, *mapActionError) {
	if options.op == "quick" {
		if options.node == "" {
			return nil, 0, &mapActionError{Code: "node-required", Message: "--node is required for quick"}
		}
		if !slices.Contains(prepared.plan.Nodes, options.node) {
			return nil, 0, &mapActionError{Code: "node-not-found", Message: "node is not an exact testable member of the group"}
		}
		return []string{options.node}, prepared.plan.QuickBytes, nil
	}
	if options.node != "" {
		if !slices.Contains(prepared.plan.Nodes, options.node) {
			return nil, 0, &mapActionError{Code: "node-not-found", Message: "node is not an exact testable member of the group"}
		}
		bytes, _ := prepared.runner.Cfg.Speed.BenchTotalBytes()
		return []string{options.node}, bytes, nil
	}
	bytes, _ := prepared.runner.Cfg.Speed.BenchTotalBytes()
	return append([]string(nil), prepared.plan.Nodes...), bytes, nil
}

func mapActionMeasurementRunner(runner *guard.Runner, op string) *guard.Runner {
	if op != "quick" {
		return runner
	}
	copyRunner := guard.Runner{Cfg: runner.Cfg, Core: runner.Core, Store: runner.Store, Log: runner.Log}
	copyRunner.Cfg.Speed.BenchStreams = 1
	return &copyRunner
}

func appendMapActionNotice(current, next string) string {
	if current == "" {
		return next
	}
	if next == "" {
		return current
	}
	return current + "; " + next
}

func writeMapActionPlanError(out io.Writer, query, code, message string, retryable bool) error {
	plan := mapActionPlan{Schema: mapActionSchema, Op: "plan", Query: query, Group: query,
		Nodes: make([]string, 0), SelectableNodes: make([]string, 0),
		Error: &mapActionError{Code: code, Message: message, Retryable: retryable}}
	if err := json.NewEncoder(out).Encode(plan); err != nil {
		return err
	}
	return mapActionCommandError{result: *plan.Error}
}

func writeMapActionResultError(out io.Writer, op, group, status string, actionErr *mapActionError) error {
	result := mapActionResult{Schema: mapActionSchema, Event: "result", Op: op, Group: group, Status: status,
		Samples: make([]mapActionSample, 0), Selections: make([]mapActionSelection, 0), Error: actionErr}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return err
	}
	if status == "cancelled" {
		return nil
	}
	return mapActionCommandError{result: *actionErr}
}

func mapActionProgressPhase(progress guard.ScanProgress) string {
	if progress.Result == nil {
		return "probe"
	}
	return "download"
}

func encodeMapActionSample(sample model.Sample) mapActionSample {
	result := mapActionSample{Node: sample.Node, Bytes: sample.Bytes}
	if sample.Mbps > 0 && !math.IsNaN(sample.Mbps) && !math.IsInf(sample.Mbps, 0) {
		result.Mbps = floatPointer(sample.Mbps)
	}
	if latency, ok := sample.ProbeLatency(); ok {
		result.LatencyMS = intPointer(latency)
	}
	if sample.Error != "" {
		message := "measurement failed"
		if strings.HasPrefix(sample.Error, "204 probe: HTTP ") {
			message = strings.TrimPrefix(sample.Error, "204 probe: ")
		}
		result.Error = &mapActionError{Code: "measurement-failed", Message: message, Retryable: true}
	}
	return result
}

func encodeMapActionSelection(selection guard.SelectionResult) mapActionSelection {
	result := mapActionSelection{Group: selection.Group, Action: selection.Action}
	if selection.Before != "" {
		result.Before = stringPointer(selection.Before)
	}
	if selection.After != "" {
		result.After = stringPointer(selection.After)
	}
	if selection.Reason != "" {
		result.Reason = stringPointer(selection.Reason)
	}
	return result
}

func classifyMapActionError(err error, fallback string) *mapActionError {
	switch {
	case errors.Is(err, context.Canceled):
		return &mapActionError{Code: "cancelled", Message: "map action cancelled", Retryable: true}
	case errors.Is(err, history.ErrBudget):
		return &mapActionError{Code: "insufficient-quota", Message: "download quota is exhausted"}
	case errors.Is(err, guard.ErrManualOverride):
		return &mapActionError{Code: "stale-preview", Message: "live selection changed after preview", Retryable: true}
	case errors.Is(err, guard.ErrCountryBlocked):
		return &mapActionError{Code: "country-blocked", Message: "Google 地区校验未通过，已保留原节点", Retryable: true}
	default:
		message := "map action failed"
		if fallback == "measurement-failed" {
			message = "measurement did not complete"
		} else if fallback == "selection-failed" {
			message = "selection did not complete"
		}
		return &mapActionError{Code: fallback, Message: message, Retryable: true}
	}
}

func checkedMultiply(left, right int64) (int64, bool) {
	if left < 0 || right < 0 || left != 0 && right > math.MaxInt64/left {
		return 0, false
	}
	return left * right, true
}

func stringPointer(value string) *string  { return &value }
func intPointer(value int) *int           { return &value }
func floatPointer(value float64) *float64 { return &value }

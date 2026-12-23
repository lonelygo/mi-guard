package guard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/policy"
)

// SetControl never selects a node. Snapshot and update are serialized against
// all production commits (including a commit after a slow country check).
func (r *Runner) SetControl(ctx context.Context, name, expected, mode string, ttl time.Duration, allowHard bool) (out history.Control, err error) {
	if _, ok := r.Managed(name); !ok || name == r.Cfg.Mihomo.TestGroup {
		return out, errors.New("请选择纳管主组的完整名称")
	}
	switch mode {
	case "pin":
		if ttl < time.Second || ttl > 24*time.Hour {
			return out, errors.New("固定时长须在 1 秒到 24 小时之间")
		}
	case "pause", "resume":
		if ttl != 0 || allowHard || expected != "" {
			return out, errors.New("只有 pin 支持时长、预期节点和断网恢复")
		}
	default:
		return out, errors.New("请选择 pin、pause 或 resume")
	}
	err = withSelectorLock(ctx, "apply", func() error {
		next := history.Control{}
		switch mode {
		case "pin":
			current, e := r.Core.Proxy(ctx, name)
			if e != nil {
				return e
			}
			if current.Type != "Selector" || current.Now == "" || !slices.Contains(current.All, current.Now) || expected != "" && current.Now != expected {
				return ErrManualOverride
			}
			next = history.Control{Mode: "pin", Node: current.Now, Until: time.Now().UTC().Add(ttl), AllowHardFailure: allowHard}
		case "pause":
			next.Mode = "pause"
		}
		var updateErr error
		out, updateErr = r.Store.UpdateControl(ctx, name, func(old history.Control) history.Control {
			next.ManualNode = old.ManualNode
			return next
		})
		return updateErr
	})
	return out, err
}

func (r *Runner) automaticBlock(group, node, trigger string) (string, error) {
	if r.Store == nil {
		return "", nil
	}
	choice, err := r.Store.Control(group)
	if err != nil {
		return "", fmt.Errorf("读取自动选线保护状态失败: %w", err)
	}
	if choice.Mode == "pause" {
		return "自动选线已暂停，继续监测", nil
	}
	if choice.Mode == "pin" && choice.Node == node && !(trigger == "hardFailure" && choice.AllowHardFailure) {
		return "已固定当前节点至 " + choice.Until.Local().Format("01-02 15:04:05"), nil
	}
	return "", nil
}

func automaticSamples(group config.Group, gate policy.LatencyGate, measured []model.Sample) []model.Sample {
	filtered := gate.Filter(measured)
	if group.Exclude == "" {
		return filtered
	}
	return slices.DeleteFunc(slices.Clone(filtered), func(s model.Sample) bool { return group.Excluded(s.Node) })
}

func allProbeOnly(group config.Group, measured []model.Sample) bool {
	return len(measured) > 0 && !slices.ContainsFunc(measured, func(s model.Sample) bool { return !group.Excluded(s.Node) })
}

func rankReplacements(group config.Group, current string, evidence, past []model.Sample, gate policy.LatencyGate, tolerance float64) []model.Sample {
	filtered := automaticSamples(group, gate, withoutNode(evidence, current))
	filtered = slices.DeleteFunc(filtered, func(s model.Sample) bool { return group.MinMbps > 0 && s.Mbps < group.MinMbps })
	return policy.Rank(current, filtered, past, tolerance)
}

func (r *Runner) isManual(group, current string) bool {
	if r.Store == nil || r.Cfg.Selection.ManualBandwidthPct <= 0 || r.Cfg.Selection.ManualLatencyPct < 100 {
		return false
	}
	c, err := r.Store.Control(group)
	return err == nil && current != "" && c.ManualNode == current
}

// Compare with the SAME eligible challenger, never a synthetic maximum of
// one node's throughput and a different node's minimum latency.
func (r *Runner) manualInRange(current, other model.Sample) bool {
	p := r.Cfg.Selection
	if !policy.HasBandwidth(current) || !policy.HasBandwidth(other) || current.Mbps*100 < other.Mbps*p.ManualBandwidthPct {
		return false
	}
	ms, a := current.ProbeLatency()
	alt, b := other.ProbeLatency()
	return !a || !b || float64(ms)*100 <= float64(alt)*p.ManualLatencyPct
}

// Explain the measurements that crossed a boundary, including fallback
// candidates. The actual replacement may differ from the first-ranked one.
func (r *Runner) manualComparison(current, chosen model.Sample) string {
	if !policy.HasBandwidth(current) || !policy.HasBandwidth(chosen) {
		return "手选节点未能完成带宽复测"
	}
	p := r.Cfg.Selection
	note := fmt.Sprintf("手选复测 %.2f Mbps，替代节点 %.2f Mbps，保留门槛 %.2f Mbps（%g%%）", current.Mbps, chosen.Mbps, chosen.Mbps*p.ManualBandwidthPct/100, p.ManualBandwidthPct)
	currentMS, a := current.ProbeLatency()
	chosenMS, b := chosen.ProbeLatency()
	if a && b {
		note += fmt.Sprintf(" · 延迟 %d ms，保留上限 %.2f ms（%g%%）", currentMS, float64(chosenMS)*p.ManualLatencyPct/100, p.ManualLatencyPct)
	}
	return note
}

// Return only candidates that actually exceed the manual preference on at
// least one axis and pass the normal minimum and outlier checks. When the
// top-ranked replacement is inside tolerance the operator's choice stands.
func (r *Runner) manualAlternatives(group config.Group, current model.Sample, evidence, past []model.Sample, gate policy.LatencyGate) []model.Sample {
	ranked := rankReplacements(group, current.Node, evidence, past, gate, r.Cfg.Selection.NearBestPct)
	if len(ranked) == 0 || current.Mbps < group.MinMbps || !policy.HasBandwidth(current) {
		return ranked
	}
	if r.manualInRange(current, ranked[0]) {
		return nil
	}
	return slices.DeleteFunc(ranked, func(s model.Sample) bool { return r.manualInRange(current, s) })
}

func (d *daemonRuntime) manualCheck(ctx context.Context, group config.Group, current model.Sample, fresh, past []model.Sample, gate policy.LatencyGate) bool {
	if len(fresh) > 1 {
		return len(d.runner.manualAlternatives(group, current, fresh, past, gate)) > 0
	}
	names, err := d.candidates(ctx, group.Name)
	if err != nil {
		return false
	}
	known, _ := d.candidateHistory(ctx, names, past, time.Now().Add(-d.runner.Cfg.Selection.MaxAge))
	return len(d.runner.manualAlternatives(group, current, known, past, gate)) > 0
}

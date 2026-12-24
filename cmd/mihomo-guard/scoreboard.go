package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/scoreboard"
)

type scoreOptions struct {
	days        int
	group       string
	csv, survey bool
}

func writeScoreboard(ctx context.Context, w io.Writer, path string, o scoreOptions, now time.Time) error {
	if o.days < 1 || o.days > 93 {
		return errors.New("--days 取值为 1 至 93")
	}
	if o.survey && (o.csv || o.group == "") {
		return errors.New("补测请单独使用 --survey -g 直出组全名")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return errors.New("无法读取 guard 配置，请检查所选 YAML")
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	client := mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret)
	if o.group != "" {
		i := slices.IndexFunc(cfg.Groups, func(c config.Group) bool { return c.Name == o.group })
		if i < 0 {
			return errors.New("找不到这个纳管组，请使用完整组名")
		}
		if o.survey {
			r := guard.Runner{Cfg: cfg, Core: client, Store: store}
			result, err := r.Survey(ctx, cfg.Groups[i])
			if err != nil {
				reason := "请检查内核、隔离测速组和线路状态"
				switch {
				case errors.Is(err, history.ErrBudget):
					reason = "剩余额度不足"
				case errors.Is(err, guard.ErrExitChanged):
					reason = "当前选择或成员发生了变化"
				case errors.Is(err, guard.ErrExitConfiguration):
					reason = "仅支持已配置 Google 国家与 Trace 的直出组"
				case errors.Is(err, guard.ErrExitRestore):
					reason = "未能确认测速专用组已还原，请检查其当前选择"
				case errors.Is(err, guard.ErrExitPersistence):
					reason = "无法保存观测结果"
				case errors.Is(err, guard.ErrSurveyLimited):
					reason = "Google 已限流，请稍后再试"
				}
				return fmt.Errorf("补测中止，已检查 %d/%d。%s", result.Checked, result.Total, reason)
			}
			return json.NewEncoder(w).Encode(result)
		}
		cfg.Groups = cfg.Groups[i : i+1]
	}
	in := scoreboard.Input{Config: cfg, From: now.Add(-time.Duration(o.days) * 24 * time.Hour), Until: now}
	var warnings []string
	// Inventory is read-only. Failure never discards historical data and an
	// offline member is never presented as a currently selectable proxy.
	listCtx, stop := context.WithTimeout(ctx, 2500*time.Millisecond)
	in.Inventory, err = client.Inventory(listCtx)
	stop()
	if err != nil {
		in.Inventory = nil
		warnings = append(warnings, "内核清单不可用，显示历史记录，暂停导出节点名单。")
	}
	in.Snapshot, err = store.ReadOnlySnapshot()
	if err != nil {
		warnings = append(warnings, "无法读取旧测速账本，仅显示已归档的测量。")
	}
	in.History, err = store.Scores(ctx, in.From, in.Until)
	if err != nil {
		return errors.New("无法读取出口记分板，请检查历史数据库")
	}
	// A legacy watch may be the only surviving evidence when Trace failed.
	// Append it after the IP journal, whose paired readings win exact ties.
	watches, watchErr := store.CountryWatches()
	if watchErr != nil {
		warnings = append(warnings, "未能补充上次地区巡检记录。")
	} else {
		for _, g := range cfg.Groups {
			paths := []string{""}
			if g.Chain != "" {
				paths = append(paths, g.Chain)
			}
			for _, chain := range paths {
				w, ok := watches[history.CountryWatchKey(g.Name, chain)]
				if !ok || w.Google.At.IsZero() || w.Expected != g.GoogleCountry {
					continue
				}
				in.History.Events = append(in.History.Events, history.ScoreEvent{
					Kind: history.ScoreExit, Source: history.ScoreSnapshot, Group: g.Name, Chain: chain,
					Node: w.Node, At: w.Google.At, Google: w.Google.Country, Reason: w.Google.Reason,
				})
			}
		}
	}
	in.Decisions, err = store.DecisionsBetween(ctx, in.From, in.Until)
	if err != nil {
		warnings = append(warnings, "未能补充旧版选线决策。")
	}
	in.Stability, err = store.Stability(ctx, in.From, in.Until)
	if err != nil {
		warnings = append(warnings, "未能读取长连接与应用异常记录。")
	} else if start := in.Until.Add(-history.ScoreRetention); start.Before(in.From) {
		older, readErr := store.StabilityProbes(ctx, start, in.From)
		if readErr != nil {
			warnings = append(warnings, "未能补充早期静默轮次，连续通过次数可能不完整。")
		} else {
			in.Stability = append(in.Stability, older...)
		}
	}
	locateStabilityEntries(cfg, in.Stability)
	locateEntries(cfg, in.History.Events, nil)
	board := scoreboard.Build(in)
	board.Warnings = warnings
	if o.csv {
		return scoreCSV(w, board)
	}
	return json.NewEncoder(w).Encode(board)
}

func safeCell(v string) string {
	if trimmed := strings.TrimSpace(v); len(trimmed) > 0 && strings.ContainsAny(trimmed[:1], "=+-@") {
		return "'" + v
	}
	return v
}

func scoreCSV(w io.Writer, b scoreboard.Board) error {
	out := csv.NewWriter(w)
	if err := out.Write([]string{"起始时间", "截至时间", "策略组", "路径", "目标地区", "节点", "最近观测", "本次 IP",
		"CF", "Google", "未确认原因", "符合率", "符合", "不符", "未确认", "有效天数", "CF 与 Google 不同", "配对次数",
		"心跳失败", "心跳次数", "完整扫描成功", "完整扫描总数", "中位 Mbps", "中位延迟 ms", "最近 Trace IP", "Trace 时间", "时段内关联 IP", "仅探测", "静默通过", "静默断开", "保活通过", "保活断开", "未判定", "应用异常事件", "失败尝试"}); err != nil {
		return err
	}
	for _, g := range b.Groups {
		for _, r := range g.Nodes {
			date, ip, cf, google, reason := "", "", "", "", ""
			if e := r.Latest; e != nil {
				date, ip, cf, google, reason = e.At.Format(time.RFC3339), e.IP, e.CF, e.Google, e.Reason
			}
			value := func(x float64) string {
				if x <= 0 {
					return ""
				}
				return strconv.FormatFloat(x, 'f', 2, 64)
			}
			var latestIP, traceDate, rate string
			if t := r.LastTrace; t != nil && t.TraceAt != nil {
				latestIP, traceDate = t.IP, t.TraceAt.Format(time.RFC3339)
			}
			if known := r.Matched + r.Mismatched; known > 0 {
				rate = strconv.FormatFloat(100*float64(r.Matched)/float64(known), 'f', -1, 64) + "%"
			}
			fields := []string{b.From.Format(time.RFC3339), b.Until.Format(time.RFC3339), g.Name, g.Path, g.Target, r.Name, date, ip, cf, google, reason, rate,
				strconv.Itoa(r.Matched), strconv.Itoa(r.Mismatched), strconv.Itoa(r.Unknown), strconv.Itoa(r.Days),
				strconv.Itoa(r.Different), strconv.Itoa(r.Compared), strconv.FormatInt(r.PulseFailures, 10), strconv.FormatInt(r.Pulses, 10),
				strconv.Itoa(r.Sweeps - r.SweepFailures), strconv.Itoa(r.Sweeps), value(r.Mbps), value(r.DelayMS),
				latestIP, traceDate, strings.Join(r.Related, " | ")}
			var st scoreboard.Stability
			if r.Stability != nil {
				st = *r.Stability
			}
			fields = append(fields, strconv.FormatBool(r.ProbeOnly), strconv.Itoa(st.IdleOK), strconv.Itoa(st.IdleLost), strconv.Itoa(st.PingOK), strconv.Itoa(st.PingLost), strconv.Itoa(st.Inconclusive), strconv.Itoa(st.Incidents), strconv.Itoa(st.Attempts))
			for i, v := range fields {
				fields[i] = safeCell(v)
			}
			if err := out.Write(fields); err != nil {
				return err
			}
		}
	}
	out.Flush()
	return out.Error()
}

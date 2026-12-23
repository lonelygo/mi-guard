package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

type egressOptions struct {
	list, googleCountry bool
	group, node         string
}

type dashboardExitGroup struct {
	Name  string   `json:"name"`
	Chain string   `json:"chain"`
	Node  string   `json:"node"`
	Nodes []string `json:"nodes"`
	Issue string   `json:"issue,omitempty"`
}

func writeEgress(ctx context.Context, out io.Writer, path string, options egressOptions) error {
	if options.list && (options.group != "" || options.node != "" || options.googleCountry) {
		return errors.New("--list 只列出线路，请单独使用")
	}
	if options.googleCountry && options.node != "" {
		return errors.New("--google-country 用于当前出口，请仅用 -g 指定策略组")
	}
	if !options.list && options.group == "" {
		return errors.New("请通过 -g 指定 --list 中的策略组")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return errors.New("无法读取 guard 配置，请检查配置文件")
	}
	if !options.list && cfg.Speed.TraceURL == "" {
		return errors.New("请在 guard 配置中设置 speedtest.trace_url 以查询公网出口")
	}
	r := guard.Runner{
		Cfg:   cfg,
		Core:  mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret),
		Store: history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay),
	}
	// A query can briefly wait for a bandwidth measurement to release the test
	// selector. Bound the wait even when the caller is a foreground App window.
	ctx, cancel := context.WithTimeout(ctx, max(30*time.Second, 2*cfg.Speed.Timeout))
	defer cancel()
	targets, err := r.ExitTargets(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return exitDiagnostic(ctx.Err())
		}
		return errors.New("无法读取内核的出口线路，请检查 Mihomo 连接与配置")
	}
	if options.list {
		groups := make([]dashboardExitGroup, 0, len(targets))
		for _, t := range targets {
			nodes := make([]string, 0, len(t.Nodes))
			for _, n := range t.Nodes {
				nodes = append(nodes, dashboardLabel(n))
			}
			groups = append(groups, dashboardExitGroup{
				Name: dashboardLabel(t.Group), Chain: dashboardLabel(t.Chain), Node: dashboardLabel(t.Current),
				Nodes: nodes, Issue: t.Issue,
			})
		}
		return json.NewEncoder(out).Encode(struct {
			Groups []dashboardExitGroup `json:"groups"`
		}{groups})
	}
	group, node, err := resolveEgressTarget(targets, options.group, options.node)
	if err != nil {
		return err
	}
	var observation history.ExitObservation
	if options.googleCountry {
		observation, err = r.ObserveCurrentExitRegions(ctx, group)
	} else {
		observation, err = r.ObserveExit(ctx, group, node)
	}
	if err != nil {
		return exitDiagnostic(errors.Join(err, ctx.Err()))
	}
	reading := dashboardExit(observation)
	locateEntries(cfg, nil, nil, reading)
	return json.NewEncoder(out).Encode(reading)
}

// Controller and trace errors may contain a credential-bearing URL. Only
// return messages safe to put verbatim in the dashboard.
func exitDiagnostic(err error) error {
	switch {
	case errors.Is(err, guard.ErrExitRestore):
		return errors.New("专用测速组的选项已变化或恢复失败，请在内核中检查测速组")
	case errors.Is(err, history.ErrGoogleRegionSuperseded):
		return errors.New("查询结果已被较新的观测取代，请重新查询当前出口")
	case errors.Is(err, guard.ErrExitPersistence):
		return errors.New("已读到出口，但写入观测记录失败，请检查历史目录的可写权限")
	case errors.Is(err, guard.ErrExitChanged):
		return errors.New("查询期间线路发生了变化，请重新查询当前出口")
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("出口查询超时，请稍后重试")
	case errors.Is(err, guard.ErrExitNoPublicIP):
		return errors.New("查询服务没有返回有效的公网 IP，请检查 speedtest.trace_url")
	case errors.Is(err, guard.ErrExitListener):
		return errors.New("这条链需要专属监听。请在 Mihomo 的 listeners 中添加本机 mixed 监听，并将 proxy 设为该链节点的全名")
	case errors.Is(err, guard.ErrExitConfiguration):
		return errors.New("请检查 speedtest.trace_url 和该线路的本地监听配置")
	default:
		return errors.New("无法核实这条线路的出口，请检查内核连接、监听绑定和查询服务")
	}
}

func resolveEgressTarget(targets []guard.ExitTarget, group, node string) (string, string, error) {
	var selected *guard.ExitTarget
	for i := range targets {
		t := &targets[i]
		if t.Group == group || dashboardLabel(t.Group) == group {
			if selected != nil {
				return "", "", errors.New("策略组名称有歧义，请检查内核中的名称")
			}
			selected = t
		}
	}
	if selected == nil {
		return "", "", errors.New("该策略组没有可核实的出口，请刷新线路列表")
	}
	if selected.Issue == guard.ExitIssueFixedListenerRequired {
		return "", "", exitDiagnostic(guard.ErrExitListener)
	}
	if selected.Issue != "" {
		return "", "", exitDiagnostic(guard.ErrExitUnavailable)
	}
	if node == "" {
		return selected.Group, "", nil
	}
	if selected.Chain != "" {
		if selected.Current != "" && (node == selected.Current || node == dashboardLabel(selected.Current)) {
			return selected.Group, selected.Current, nil
		}
		return "", "", errors.New("链式出口只能查询当前路径")
	}
	var match string
	for _, candidate := range selected.Nodes {
		if candidate != node && dashboardLabel(candidate) != node {
			continue
		}
		if match != "" && match != candidate {
			return "", "", errors.New("节点名称有歧义，请检查内核中的名称")
		}
		match = candidate
	}
	if match == "" {
		return "", "", errors.New("该组已没有这个可查询节点，请刷新线路列表")
	}
	return selected.Group, match, nil
}

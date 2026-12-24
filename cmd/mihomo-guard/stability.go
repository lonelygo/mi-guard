package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/notify"
)

type controlOptions struct {
	group, mode, expected string
	ttl                   time.Duration
	allowHard             bool
}

type stabilityOptions struct {
	group, node string
	days        int
	probe       bool
	report      bool
	ping        time.Duration
	pingSet     bool
}

func writeControl(ctx context.Context, w io.Writer, path string, o controlOptions) error {
	if o.mode != "pin" && o.expected != "" {
		return errors.New("--expected 仅用于固定操作")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return errors.New("无法读取 guard 配置")
	}
	r := guard.Runner{Cfg: cfg, Store: history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay), Core: mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret)}
	c, err := r.SetControl(ctx, o.group, o.expected, o.mode, o.ttl, o.allowHard)
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(c)
}

func writeStability(ctx context.Context, w io.Writer, path string, o stabilityOptions) error {
	if o.report && !o.probe {
		return errors.New("--report 需要 --probe")
	}
	if o.days < 1 || o.days > 93 {
		return errors.New("--days 取值为 1 至 93")
	}
	if !o.probe && o.pingSet {
		return errors.New("--ping-interval 需要 --probe")
	}
	cfg, err := config.LoadGuard(path)
	if err != nil {
		return errors.New("无法读取 guard 配置")
	}
	store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
	if o.probe {
		if o.group == "" {
			return errors.New("--probe 需要 -g 主组全名")
		}
		cfg, err = config.Load(path)
		if err != nil {
			return err
		}
		ping := cfg.LongConnection.PingInterval
		if o.pingSet {
			ping = o.ping
		}
		r := guard.Runner{Cfg: cfg, Store: store, Core: mihomo.New(cfg.Mihomo.Controller, cfg.Mihomo.Secret)}
		r.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
		sender := notify.New(cfg.Notifications, path, r.Log)
		defer sender.Close()
		r.TryNotifyEvent = sender.TrySendEvent
		rows, probeErr := r.StabilitySweep(ctx, o.group, o.node, ping)
		locateStabilityEntries(cfg, rows)
		return writeStabilityResult(w, rows, probeErr, o.report)
	}
	now := time.Now()
	rows, err := store.Stability(ctx, now.Add(-time.Duration(o.days)*24*time.Hour), now)
	if err != nil {
		return err
	}
	rows = slices.DeleteFunc(rows, func(e history.StabilityEvent) bool {
		return o.group != "" && o.group != e.Group || o.node != "" && o.node != e.Node
	})
	if rows == nil {
		rows = []history.StabilityEvent{}
	}
	locateStabilityEntries(cfg, rows)
	return json.NewEncoder(w).Encode(rows)
}

func writeStabilityResult(w io.Writer, rows []history.StabilityEvent, probeErr error, report bool) error {
	if errors.Is(probeErr, guard.ErrExitRestore) {
		return errors.New("未能确认隔离测速组已还原，请检查其当前选择")
	}
	var warning string
	switch {
	case errors.Is(probeErr, history.ErrBudget):
		warning = "长连接测试剩余额度不足，已停止新探测"
		probeErr = errors.New(warning)
	case probeErr != nil:
		warning = "本轮部分探测未完成或未能保存，请核对探测记录。"
	}
	if report && len(rows) > 0 {
		return json.NewEncoder(w).Encode(struct {
			Readings []history.StabilityEvent `json:"readings"`
			Warning  string                   `json:"warning,omitempty"`
		}{rows, warning})
	}
	if probeErr != nil {
		return fmt.Errorf("长连接测试未完成: %w", probeErr)
	}
	if len(rows) == 0 {
		return errors.New("该组没有完成长连接测试的节点")
	}
	return json.NewEncoder(w).Encode(rows)
}

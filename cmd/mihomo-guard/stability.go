package main

import (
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
		rows, probeErr := r.StabilitySweep(ctx, o.group, o.node, ping)
		if probeErr == nil && len(rows) > 0 {
			if err := json.NewEncoder(w).Encode(rows); err != nil {
				return errors.Join(err, probeErr)
			}
		}
		if errors.Is(probeErr, guard.ErrExitRestore) {
			return errors.New("未能确认隔离测速组已还原，请检查其当前选择")
		}
		if errors.Is(probeErr, history.ErrBudget) {
			return errors.New("长连接测试剩余额度不足，已停止新探测")
		}
		if probeErr != nil {
			return fmt.Errorf("长连接测试未完成: %w", probeErr)
		}
		return nil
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
	return json.NewEncoder(w).Encode(rows)
}

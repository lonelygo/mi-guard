package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

const matchPageSize = 4

// A separate read keeps app names and destinations out of normal map frames,
// general diagnostics and the controller-dependent route evidence request.
func writeMatchContext(ctx context.Context, out io.Writer, path, selectedRange, key string, page int, now time.Time) error {
	period, err := mapContextPeriod(selectedRange, now)
	if err != nil || period.Start == nil || period.End == nil {
		return errors.New("MATCH details require --range day, week or month")
	}
	if _, err := hex.DecodeString(key); len(key) != 32 || err != nil || page < 0 || page > math.MaxInt/matchPageSize {
		return errors.New("invalid MATCH route or page")
	}
	cfg, err := config.LoadGuard(path)
	if err != nil {
		return errors.New("无法读取 guard 配置，请检查所选 YAML 的格式和配置项")
	}
	result := struct {
		Range        string `json:"range"`
		MatchHistory struct {
			Enabled  bool `json:"enabled"`
			PageSize int  `json:"pageSize"`
			history.MatchPage
		} `json:"matchHistory"`
	}{Range: selectedRange}
	result.MatchHistory.PageSize = matchPageSize
	result.MatchHistory.Enabled = cfg.FlightMap.MatchDetailsEnabled()
	if result.MatchHistory.Enabled {
		store := history.New(cfg.History.File, cfg.History.SamplesPerNode, cfg.Speed.BillingDay)
		result.MatchHistory.MatchPage, err = store.MatchHistory(ctx, key, *period.Start, *period.End, page*matchPageSize, matchPageSize)
		if err != nil {
			return errors.New("无法读取本机 MATCH 明细，请检查分析数据库的权限或版本")
		}
	}
	return json.NewEncoder(out).Encode(result)
}

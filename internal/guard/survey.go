package guard

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/probe"
)

var ErrSurveyLimited = errors.New("Google country lookup rate limited")

type SurveyResult struct {
	Total     int `json:"total"`
	Checked   int `json:"checked"`
	Unknown   int `json:"unknown"`
	WithoutIP int `json:"withoutIP"`
}

// Survey collects independent evidence at the operator's request. It never
// submits a ranking, changes the country watch or grants a selection permit.
func (r *Runner) Survey(ctx context.Context, group config.Group) (SurveyResult, error) {
	var result SurveyResult
	managed, ok := r.Managed(group.Name)
	if !ok || managed != group || group.GoogleCountry == "" || group.Mode != config.GroupModeSelector || group.Chain != "" || r.Cfg.Speed.TraceURL == "" {
		return result, ErrExitConfiguration
	}
	target, err := r.exitTarget(ctx, group.Name)
	if err != nil {
		return result, err
	}
	return r.surveyNodes(ctx, group, target)
}

func (r *Runner) surveyNodes(ctx context.Context, group config.Group, target ExitTarget) (SurveyResult, error) {
	var result SurveyResult
	nodes := target.Nodes
	if group.Exclude != "" {
		exclude, err := regexp.Compile(group.Exclude)
		if err != nil {
			return result, ErrExitConfiguration
		}
		nodes = slices.DeleteFunc(nodes, exclude.MatchString)
	}
	if target.Current == "" || len(nodes) == 0 {
		return result, ErrExitChanged
	}
	result.Total = len(nodes)
	for _, node := range nodes {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		ledger, err := r.Store.ReadOnlySnapshot()
		if err != nil {
			return result, err
		}
		if r.Cfg.Speed.ReservationLimit()-ledger.UsedBytes < probe.GoogleCountryReadLimit {
			return result, history.ErrBudget
		}
		o, err := r.inspectCountry(ctx, group, target.Current, node, false, history.ScoreSurvey)
		if err != nil {
			return result, err
		}
		if o.Google == nil {
			return result, errors.New("missing country observation")
		}
		result.Checked++
		if o.IP == "" {
			result.WithoutIP++
		}
		if o.Google.Status != history.GoogleRegionObserved {
			result.Unknown++
			switch o.Google.Reason {
			case "budget":
				return result, history.ErrBudget
			case "rate_limited":
				return result, ErrSurveyLimited
			}
		}
	}
	return result, nil
}

//go:build !cgo

package history

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

func (s *Store) RecordDownloadEntries(context.Context, model.Sample) error {
	return ErrAnalyticsUnavailable
}
func (s *Store) LoadDownloadEntries(context.Context, []model.Sample) error { return nil }
func (s *Store) LoadTraceEntries(context.Context, []ExitObservation) error { return nil }

func (s *Store) RecordDecision(context.Context, Decision) error    { return ErrAnalyticsUnavailable }
func (s *Store) RecordExit(context.Context, ExitObservation) error { return ErrAnalyticsUnavailable }

func (s *Store) RecentDecisions(context.Context, int) ([]Decision, error) {
	if _, err := os.Stat(s.analyticsPath()); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return nil, ErrAnalyticsUnavailable
}

func (s *Store) DecisionsBetween(ctx context.Context, _, _ time.Time) ([]Decision, error) {
	return s.RecentDecisions(ctx, 0)
}
func (s *Store) DecisionByID(context.Context, string) (Decision, error) {
	if _, err := os.Stat(s.analyticsPath()); errors.Is(err, os.ErrNotExist) {
		return Decision{}, ErrDecisionNotFound
	}
	return Decision{}, ErrAnalyticsUnavailable
}
func (s *Store) addRouteBuckets(context.Context, []RouteBucket, []matchRecord, string) error {
	return ErrAnalyticsUnavailable
}
func (s *Store) MatchHistory(context.Context, string, time.Time, time.Time, int, int) (MatchPage, error) {
	return MatchPage{}, ErrAnalyticsUnavailable
}
func (s *Store) PruneMatchHistory(context.Context) error { return nil }
func (s *Store) routeBuckets(context.Context, time.Time, time.Time, RouteInterval) ([]RouteBucket, error) {
	if _, err := os.Stat(s.analyticsPath()); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return nil, ErrAnalyticsUnavailable
}
func (s *Store) LatestExits(context.Context) ([]ExitObservation, error) {
	if _, err := os.Stat(s.analyticsPath()); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return nil, ErrAnalyticsUnavailable
}

func (s *Store) RecordExitFrom(context.Context, ExitObservation, string) error {
	return ErrAnalyticsUnavailable
}
func (s *Store) ClaimStabilityRecovery(context.Context, string, time.Time) (bool, error) {
	return false, ErrAnalyticsUnavailable
}
func (s *Store) RetryStabilityRecovery(context.Context, string, time.Time) error {
	return ErrAnalyticsUnavailable
}
func (s *Store) RecordStability(context.Context, StabilityEvent) error {
	return ErrAnalyticsUnavailable
}
func (s *Store) StabilityProbes(context.Context, time.Time, time.Time) ([]StabilityEvent, error) {
	return nil, ErrAnalyticsUnavailable
}
func (s *Store) Stability(context.Context, time.Time, time.Time) ([]StabilityEvent, error) {
	return nil, ErrAnalyticsUnavailable
}
func (s *Store) saveScores(context.Context, []ScoreEvent) error { return ErrAnalyticsUnavailable }
func (s *Store) addPulse(context.Context, time.Time, ScorePulse) error {
	return ErrAnalyticsUnavailable
}
func (s *Store) Scores(context.Context, time.Time, time.Time) (ScoreHistory, error) {
	return ScoreHistory{}, ErrAnalyticsUnavailable
}
func (s *Store) ExitChanges(context.Context, string) ([]ExitChange, error) {
	return nil, ErrAnalyticsUnavailable
}
func (s *Store) DueExitChanges(context.Context) ([]ExitChange, error) {
	return nil, ErrAnalyticsUnavailable
}
func (s *Store) ClaimExitChange(context.Context, string) (bool, error) {
	return false, ErrAnalyticsUnavailable
}
func (s *Store) RetryExitChange(context.Context, string) error { return ErrAnalyticsUnavailable }

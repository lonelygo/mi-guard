package history

import (
	"context"
	"errors"
	"time"
)

// CountryWatch is keyed by selector and path. A chain's physical front and
// its final exit have independent evidence, even if Trace is unavailable.
type CountryWatch struct {
	Node     string                  `json:"node"`
	Expected string                  `json:"expected"`
	Google   GoogleRegionObservation `json:"google"`
	// A preflight predates the new selection. Keep the verified commit time
	// separate so the dashboard doesn't rewrite the actual observation time.
	ConfirmedAt time.Time `json:"confirmedAt,omitzero"`
}

type countryState struct {
	Watches map[string]CountryWatch `json:"watches,omitempty"`
	Alerts  map[string]countryAlert `json:"alerts,omitempty"`
	Recheck map[string]time.Time    `json:"recheck,omitempty"`
}

type countryAlert struct {
	Level string    `json:"level"`
	At    time.Time `json:"at"`
}

// The version-one bandwidth ledger is read strictly by older binaries. Keep
// the small, replaceable scheduler state outside that document.
func (s *Store) readCountryState() (countryState, error) {
	var state countryState
	_, err := readHistoryJSON(s.file+".regions.json", &state)
	return state, err
}

func (s *Store) CountryWatches() (map[string]CountryWatch, error) {
	state, err := s.readCountryState()
	return state.Watches, err
}

// An unsuccessful CLI or background ranking can request an early check in
// the running daemon without sharing a process or forcing an unverified swap.
func (s *Store) RequestCountryCheck(ctx context.Context, group string) error {
	return s.WithLock(ctx, "regions", func() error {
		state, err := s.readCountryState()
		if err != nil {
			return err
		}
		if state.Recheck == nil {
			state.Recheck = make(map[string]time.Time)
		}
		state.Recheck[group] = time.Now().UTC()
		return s.writeHistoryJSON(s.file+".regions.json", state)
	})
}

func (s *Store) CountryCheckRequested(group string) (time.Time, error) {
	state, err := s.readCountryState()
	return state.Recheck[group], err
}

func CountryWatchKey(group, chain string) string {
	return group + "\x00" + chain
}

func (s *Store) RecordCountryWatch(ctx context.Context, group, chain string, watch CountryWatch) error {
	if group == "" || watch.Node == "" || watch.Expected == "" {
		return errors.New("country watch needs an exact group, member and country")
	}
	google, err := normalizeGoogleRegionObservation(watch.Google)
	if err != nil {
		return err
	}
	watch.Google = google
	return s.WithLock(ctx, "regions", func() error {
		state, err := s.readCountryState()
		if err != nil {
			return err
		}
		key := CountryWatchKey(group, chain)
		if !google.At.After(state.Watches[key].Google.At) {
			return nil
		}
		if state.Watches == nil {
			state.Watches = make(map[string]CountryWatch)
		}
		state.Watches[key] = watch
		return s.writeHistoryJSON(s.file+".regions.json", state)
	})
}

// A confirmed mismatch may replace an unknown alert. A later inconclusive
// reading cannot clear or downgrade the incident. Return false if enqueueing
// fails. After acceptance the sender may asynchronously undo failed delivery.
func (s *Store) CountryTransition(ctx context.Context, key, level string, at time.Time, enqueue func(recovered bool, retry func() error) bool) error {
	return s.WithLock(ctx, "regions", func() error {
		state, err := s.readCountryState()
		if err != nil {
			return err
		}
		previous := state.Alerts[key]
		if !at.After(previous.At) || previous.Level == level || previous.Level == "mismatch" && level == "unknown" {
			return nil
		}
		next := countryAlert{Level: level, At: at}
		retry := func() error {
			retryCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return s.undoCountryTransition(retryCtx, key, next, previous)
		}
		if !enqueue(level == "", retry) {
			return nil
		}
		if state.Alerts == nil {
			state.Alerts = make(map[string]countryAlert)
		}
		state.Alerts[key] = next
		return s.writeHistoryJSON(s.file+".regions.json", state)
	})
}

func (s *Store) undoCountryTransition(ctx context.Context, key string, failed, previous countryAlert) error {
	return s.WithLock(ctx, "regions", func() error {
		state, err := s.readCountryState()
		if err != nil {
			return err
		}
		current := state.Alerts[key]
		if current.Level != failed.Level || !current.At.Equal(failed.At) {
			return nil // A newer incident or recovery has already superseded it.
		}
		state.Alerts[key] = previous
		return s.writeHistoryJSON(s.file+".regions.json", state)
	})
}

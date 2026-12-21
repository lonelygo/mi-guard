package history

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// JobStatus is the latest scheduler result. It is deliberately independent of
// measurement history: a skipped scan or an offline controller has no sample.
type JobStatus struct {
	Kind      string    `json:"kind"`
	Group     string    `json:"group"`
	Chain     string    `json:"chain,omitempty"`
	Node      string    `json:"node,omitempty"`
	At        time.Time `json:"at,omitzero"`
	Next      time.Time `json:"next,omitzero"`
	LastValid time.Time `json:"lastValid,omitzero"`
	State     string    `json:"state"`
	Country   string    `json:"country,omitempty"`
	Expected  string    `json:"expected,omitempty"`
	Count     int       `json:"count,omitempty"`
	Total     int       `json:"total,omitempty"`
}

func (j JobStatus) Key() string { return j.Kind + "\x00" + CountryWatchKey(j.Group, j.Chain) }

func (s *Store) JobStatuses() (map[string]JobStatus, error) {
	var state map[string]JobStatus
	_, err := readHistoryJSON(s.file+".monitor.json", &state)
	return state, err
}

func (s *Store) RecordJob(ctx context.Context, j JobStatus) error {
	if j.Group == "" || j.Kind == "" || j.At.IsZero() {
		return errors.New("incomplete monitor status")
	}
	return s.WithLock(ctx, "monitor", func() error {
		rows, err := s.JobStatuses()
		if err != nil {
			return err
		}
		if rows == nil {
			rows = map[string]JobStatus{}
		}
		prev := rows[j.Key()]
		if j.At.Before(prev.At) {
			return nil
		}
		if j.LastValid.Before(prev.LastValid) {
			j.LastValid = prev.LastValid
		}
		if j.State == "ok" || j.State == "mismatch" {
			j.LastValid = j.At
		}
		rows[j.Key()] = j
		for k, row := range rows {
			if row.At.Before(s.now().Add(-ScoreRetention)) {
				delete(rows, k)
			}
		}
		return s.writeHistoryJSON(s.file+".monitor.json", rows)
	})
}

// Inspect the same lock the installed service holds. Don't create a file or
// infer liveness from the mtime of an old ledger.
func (s *Store) DaemonRunning() (bool, error) {
	f, err := os.Open(s.lockPath("daemon"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

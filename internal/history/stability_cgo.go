//go:build cgo

package history

/*
#include <sqlite3.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const stabilitySchema = `CREATE TABLE IF NOT EXISTS stability_events (
 at_ns INTEGER NOT NULL, kind TEXT NOT NULL, seq INTEGER NOT NULL,
 end_ns INTEGER NOT NULL, document BLOB NOT NULL,
 PRIMARY KEY(at_ns,kind,seq)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS stability_recoveries (
 route_id TEXT NOT NULL, loss_ns INTEGER NOT NULL, claimed_ns INTEGER NOT NULL,
 PRIMARY KEY(route_id,loss_ns)
) WITHOUT ROWID;`

// ClaimStabilityRecovery arbitrates manual and scheduled deliveries. A new
// confirmed disconnect starts another episode. Unknown results never do.
func (s *Store) ClaimStabilityRecovery(ctx context.Context, routeID string, loss time.Time) (bool, error) {
	if !stabilityRoundID.MatchString(routeID) || loss.IsZero() {
		return false, errors.New("invalid stability recovery")
	}
	var claimed bool
	err := s.writeScores(ctx, func(db *C.sqlite3) error {
		n, err := execChanged(db, "INSERT OR IGNORE INTO stability_recoveries VALUES(?,?,?)", routeID, loss.UnixNano(), s.now().UnixNano())
		claimed = n
		return err
	})
	return claimed, err
}

func (s *Store) RetryStabilityRecovery(ctx context.Context, routeID string, loss time.Time) error {
	return s.writeScores(ctx, func(db *C.sqlite3) error {
		_, err := execChanged(db, "DELETE FROM stability_recoveries WHERE route_id=? AND loss_ns=?", routeID, loss.UnixNano())
		return err
	})
}

// Replacing a prior retry summary also retracts its path attribution if
// subsequent attempts crossed routes. Never retain a per-attempt transcript.
func (s *Store) RecordStability(ctx context.Context, e StabilityEvent) error {
	if !e.valid() {
		return errors.New("invalid stability event")
	}
	if e.At.Before(s.now().Add(-ScoreRetention)) {
		return nil
	}
	doc, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.writeScores(ctx, func(db *C.sqlite3) error {
		_, err := execChanged(db, `INSERT INTO stability_events VALUES(?,?,?,?,?)
 ON CONFLICT(at_ns,kind,seq) DO UPDATE SET end_ns=excluded.end_ns,document=excluded.document
 WHERE excluded.end_ns>=stability_events.end_ns`, e.At.UnixNano(), e.Kind, int64(e.Sequence), e.End.UnixNano(), doc)
		return err
	})
}

func (s *Store) Stability(ctx context.Context, from, until time.Time) ([]StabilityEvent, error) {
	return s.stability(ctx, from, until, false)
}

// StabilityProbes excludes passive application incidents from the longer
// evidence window used for consecutive rounds.
func (s *Store) StabilityProbes(ctx context.Context, from, until time.Time) ([]StabilityEvent, error) {
	return s.stability(ctx, from, until, true)
}

func (s *Store) stability(ctx context.Context, from, until time.Time, probesOnly bool) ([]StabilityEvent, error) {
	if !from.Before(until) {
		return nil, errors.New("invalid stability interval")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, ok, err := s.openAnalytics(false)
	if err != nil || !ok {
		return nil, err
	}
	defer closeAnalytics(db)
	if exists, err := analyticsTableExists(db, "stability_events"); err != nil || !exists {
		return nil, err
	}
	if oldest := s.now().Add(-ScoreRetention); from.Before(oldest) {
		from = oldest
	}
	query := `SELECT document FROM stability_events WHERE at_ns>=? AND at_ns<?`
	if probesOnly {
		query += ` AND kind IN ('idle','ping')`
	}
	stmt, err := prepare(db, query+` ORDER BY at_ns DESC, kind DESC, seq DESC`)
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, from.UnixNano(), until.UnixNano()); err != nil {
		return nil, err
	}
	var out []StabilityEvent
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch code := C.sqlite3_step(stmt); code {
		case C.SQLITE_DONE:
			return out, nil
		case C.SQLITE_ROW:
			var e StabilityEvent
			if json.Unmarshal(columnBytes(stmt, 0), &e) != nil || !e.valid() {
				return nil, errors.New("invalid stored stability event")
			}
			out = append(out, e)
		default:
			return nil, sqliteError(db, "read stability events", code)
		}
	}
}

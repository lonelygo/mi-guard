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
	"sort"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

// LoadTraceEntries is only for the dashboard. The latest address and the
// Google check can be updated independently, including on older daemons.
// An IP match alone is insufficient to reuse a peer from an earlier probe.
func (s *Store) LoadTraceEntries(ctx context.Context, exits []ExitObservation) error {
	if len(exits) == 0 {
		return nil
	}
	db, ok, err := s.openAnalytics(false)
	if err != nil || !ok {
		return err
	}
	defer closeAnalytics(db)
	if exists, err := analyticsTableExists(db, "score_events"); err != nil || !exists {
		return err
	}
	stmt, err := prepare(db, `SELECT document FROM score_events WHERE
		at_ns IN (?,?) AND kind='exit' AND group_name=? AND chain='' AND node=?`)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)
	cutoff := s.now().Add(-ScoreRetention)
	for i := range exits {
		if err := ctx.Err(); err != nil {
			return err
		}
		o := &exits[i]
		o.EntryIP = ""
		if o.Chain != "" || o.At.Before(cutoff) {
			continue
		}
		// The score journal is indexed by Google completion time when paired.
		at := o.At
		if o.Google != nil {
			at = o.Google.At
		}
		C.sqlite3_reset(stmt)
		if err := bind(stmt, o.At.UnixNano(), at.UnixNano(), o.Group, o.Node); err != nil {
			return err
		}
		for {
			code := C.sqlite3_step(stmt)
			if code == C.SQLITE_DONE {
				break
			}
			if code != C.SQLITE_ROW {
				return sqliteError(db, "read trace peer", code)
			}
			var event ScoreEvent
			if json.Unmarshal(columnBytes(stmt, 0), &event) == nil && event.TraceAt != nil &&
				event.TraceAt.Equal(o.At) && event.IP == o.IP && event.Node == o.Node &&
				event.Group == o.Group && event.Chain == "" && event.Kind == ScoreExit {
				o.EntryIP = model.PublicPeerIP(event.EntryIP)
				break
			}
		}
	}
	return nil
}

// This schema is additive. Old daemons can still read and update the v1
// tables. A newly upgraded reader can display v0.7.5 without writing anything.
const scoreSchema = `
CREATE TABLE IF NOT EXISTS score_events(
 at_ns INTEGER NOT NULL, kind TEXT NOT NULL, group_name TEXT NOT NULL,
 chain TEXT NOT NULL, node TEXT NOT NULL, document BLOB NOT NULL,
 PRIMARY KEY(at_ns,kind,group_name,chain,node)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS score_pulses(
 bucket_ns INTEGER NOT NULL, group_name TEXT NOT NULL, chain TEXT NOT NULL, node TEXT NOT NULL,
 attempts INTEGER NOT NULL, failures INTEGER NOT NULL, total_ms INTEGER NOT NULL,
 PRIMARY KEY(bucket_ns,group_name,chain,node)
) WITHOUT ROWID;`

func ensureScores(ctx context.Context, db *C.sqlite3, now time.Time) error {
	exists, err := analyticsTableExists(db, "score_events")
	if err != nil {
		return err
	}
	if !exists {
		if err := execSQL(db, scoreSchema); err != nil {
			return err
		}
		// Seed once, before the first replacement. Earlier candidate decisions
		// do not prove an IP and must never be joined by node name alone.
		previous, err := readLatestExits(ctx, db)
		if err != nil {
			return err
		}
		for _, o := range previous {
			for _, e := range legacyScores(o) {
				if err := insertScore(db, e, now); err != nil {
					return err
				}
			}
		}
	}
	cutoff := now.Add(-ScoreRetention).UnixNano()
	if err := execSQL(db, stabilitySchema+downloadEntrySchema); err != nil {
		return err
	}
	if _, err := execChanged(db, "DELETE FROM download_entries WHERE at_ns < ?", cutoff); err != nil {
		return err
	}
	if _, err := execChanged(db, "DELETE FROM stability_events WHERE at_ns < ?", cutoff); err != nil {
		return err
	}
	if _, err := execChanged(db, "DELETE FROM stability_recoveries WHERE claimed_ns < ?", cutoff); err != nil {
		return err
	}
	if _, err := execChanged(db, "DELETE FROM score_events WHERE at_ns < ?", cutoff); err != nil {
		return err
	}
	_, err = execChanged(db, "DELETE FROM score_pulses WHERE bucket_ns < ?", cutoff)
	return err
}

func insertScore(db *C.sqlite3, e ScoreEvent, now time.Time) error {
	if e.At.IsZero() || !validScoreRoute(e.Group, e.Chain, e.Node) {
		return errors.New("invalid score identity")
	}
	if e.At.Before(now.Add(-ScoreRetention)) {
		return nil
	}
	doc, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = execChanged(db, `INSERT OR IGNORE INTO score_events(at_ns,kind,group_name,chain,node,document)
 VALUES(?,?,?,?,?,?)`, e.At.UnixNano(), e.Kind, e.Group, e.Chain, e.Node, doc)
	return err
}

func (s *Store) writeScores(ctx context.Context, fn func(*C.sqlite3) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		return err
	}
	defer closeAnalytics(db)
	return withAnalyticsTransaction(ctx, db, func() error {
		if err := ensureScores(ctx, db, s.now()); err != nil {
			return err
		}
		return fn(db)
	})
}

func (s *Store) saveScores(ctx context.Context, es []ScoreEvent) error {
	return s.writeScores(ctx, func(db *C.sqlite3) error {
		for _, e := range es {
			if err := insertScore(db, e, s.now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) addPulse(ctx context.Context, at time.Time, p ScorePulse) error {
	return s.writeScores(ctx, func(db *C.sqlite3) error {
		if at.Before(s.now().Add(-ScoreRetention)) {
			return nil
		}
		_, err := execChanged(db, `INSERT INTO score_pulses VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(bucket_ns,group_name,chain,node) DO UPDATE SET
 attempts=attempts+excluded.attempts,failures=failures+excluded.failures,total_ms=total_ms+excluded.total_ms`,
			at.UnixNano(), p.Group, p.Chain, p.Node, p.Attempts, p.Failures, p.TotalMS)
		return err
	})
}

// Scores reads [from,until). Omit the oldest partial heartbeat bucket rather
// than including failures from before the selected range.
func (s *Store) Scores(ctx context.Context, from, until time.Time) (ScoreHistory, error) {
	var h ScoreHistory
	if !from.Before(until) {
		return h, errors.New("invalid score interval")
	}
	if err := ctx.Err(); err != nil {
		return h, err
	}
	db, ok, err := s.openAnalytics(false)
	if err != nil || !ok {
		return h, err
	}
	defer closeAnalytics(db)
	if err = execSQL(db, "BEGIN"); err != nil {
		return h, err
	}
	defer execSQL(db, "ROLLBACK")
	exists, err := analyticsTableExists(db, "score_events")
	if err != nil {
		return h, err
	}
	// The App may have created the new tables before the running Homebrew
	// daemon restarted. Its legacy snapshots can still be newer than our log.
	latest, err := readLatestExits(ctx, db)
	if err != nil {
		return h, err
	}
	cutoff := s.now().Add(-ScoreRetention)
	type key struct {
		group, chain, node string
		ns                 int64
	}
	id := func(e ScoreEvent) key { return key{e.Group, e.Chain, e.Node, e.At.UnixNano()} }
	pending := make(map[key]ScoreEvent, len(latest))
	for _, o := range latest {
		for _, e := range legacyScores(o) {
			if !e.At.Before(from) && e.At.Before(until) && !e.At.Before(cutoff) {
				pending[id(e)] = e
			}
		}
	}
	merge := func() {
		if len(pending) == 0 {
			return
		}
		for _, e := range pending {
			h.Events = append(h.Events, e)
		}
		sort.SliceStable(h.Events, func(i, j int) bool {
			a, b := h.Events[i], h.Events[j]
			if !a.At.Equal(b.At) {
				return a.At.Before(b.At)
			}
			if a.Group != b.Group {
				return a.Group < b.Group
			}
			if a.Chain != b.Chain {
				return a.Chain < b.Chain
			}
			return a.Node < b.Node
		})
	}
	if !exists {
		merge()
		return h, nil
	}
	read := func(query string, row func(*C.sqlite3_stmt) error) error {
		stmt, err := prepare(db, query)
		if err != nil {
			return err
		}
		defer C.sqlite3_finalize(stmt)
		if err := bind(stmt, from.UnixNano(), until.UnixNano()); err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch code := C.sqlite3_step(stmt); code {
			case C.SQLITE_DONE:
				return nil
			case C.SQLITE_ROW:
				if err := row(stmt); err != nil {
					return err
				}
			default:
				return sqliteError(db, "read exit scores", code)
			}
		}
	}
	err = read("SELECT document FROM score_events WHERE at_ns>=? AND at_ns<? ORDER BY at_ns", func(stmt *C.sqlite3_stmt) error {
		var e ScoreEvent
		if err := json.Unmarshal(columnBytes(stmt, 0), &e); err != nil {
			return err
		}
		if e.At.IsZero() || !validScoreRoute(e.Group, e.Chain, e.Node) {
			return errors.New("invalid score event")
		}
		if e.Kind == ScoreExit {
			delete(pending, id(e))
		}
		h.Events = append(h.Events, e)
		return nil
	})
	if err != nil {
		return ScoreHistory{}, err
	}
	merge()
	err = read(`SELECT group_name,chain,node,SUM(attempts),SUM(failures),SUM(total_ms)
 FROM score_pulses WHERE bucket_ns>=? AND bucket_ns<? GROUP BY group_name,chain,node`, func(stmt *C.sqlite3_stmt) error {
		h.Pulses = append(h.Pulses, ScorePulse{Group: columnString(stmt, 0), Chain: columnString(stmt, 1), Node: columnString(stmt, 2),
			Attempts: int64(C.sqlite3_column_int64(stmt, 3)), Failures: int64(C.sqlite3_column_int64(stmt, 4)), TotalMS: int64(C.sqlite3_column_int64(stmt, 5))})
		return nil
	})
	return h, err
}

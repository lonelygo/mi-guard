//go:build cgo

package history

/*
#include <sqlite3.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"time"
)

// Only new verified observations enqueue notifications. Reading v0.7.x
// databases must never backfill alerts or modify the serving database.
const changeSchema = `CREATE TABLE IF NOT EXISTS exit_changes (
 id TEXT PRIMARY KEY, at_ns INTEGER NOT NULL, before_ip TEXT NOT NULL, after_ip TEXT NOT NULL,
 chain TEXT NOT NULL, due_ns INTEGER NOT NULL, attempts INTEGER NOT NULL, document BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS exit_changes_at ON exit_changes(at_ns DESC);
 CREATE INDEX IF NOT EXISTS exit_changes_due ON exit_changes(due_ns);`

func journalExitChange(db *C.sqlite3, member ExitChangeMember, now time.Time) error {
	before, after := member.Previous, member.Current
	if err := execSQL(db, changeSchema); err != nil {
		return err
	}
	cutoff := now.Add(-ScoreRetention)
	if _, err := execChanged(db, "DELETE FROM exit_changes WHERE at_ns < ?", cutoff.UnixNano()); err != nil {
		return err
	}
	if before.IP == after.IP || !after.At.After(before.At) || before.At.Before(cutoff) {
		return nil
	}
	events, err := readChanges(db, `WHERE at_ns>? AND at_ns<=? AND before_ip=? AND after_ip=? AND chain=? AND attempts=0
 ORDER BY at_ns DESC LIMIT 1`, after.At.Add(-ExitChangeWindow).UnixNano(), after.At.UnixNano(), before.IP, after.IP, after.Chain)
	if err != nil {
		return err
	}
	event := NewExitChange(member)
	if len(events) > 0 && events[0].CanMerge(member) {
		event = events[0]
		event.Members = append(event.Members, member)
	}
	doc, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = execChanged(db, `INSERT INTO exit_changes(id,at_ns,before_ip,after_ip,chain,due_ns,attempts,document) VALUES(?,?,?,?,?,?,0,?)
 ON CONFLICT(id) DO UPDATE SET document=excluded.document`, event.ID, event.At.UnixNano(), event.Before, event.After, event.Chain, event.At.Add(ExitChangeWindow).UnixNano(), doc)
	return err
}

func readChanges(db *C.sqlite3, tail string, args ...any) ([]ExitChange, error) {
	stmt, err := prepare(db, "SELECT document FROM exit_changes "+tail)
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(stmt)
	if err = bind(stmt, args...); err != nil {
		return nil, err
	}
	var result []ExitChange
	for {
		switch code := C.sqlite3_step(stmt); code {
		case C.SQLITE_DONE:
			return result, nil
		case C.SQLITE_ROW:
			var e ExitChange
			if err = json.Unmarshal(columnBytes(stmt, 0), &e); err != nil {
				return nil, err
			}
			result = append(result, e)
		default:
			return nil, sqliteError(db, "read exit changes", code)
		}
	}
}

func (s *Store) readExitChanges(ctx context.Context, tail string, args ...any) ([]ExitChange, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, ok, err := s.openAnalytics(false)
	if err != nil || !ok {
		return nil, err
	}
	defer closeAnalytics(db)
	if ok, err = analyticsTableExists(db, "exit_changes"); err != nil || !ok {
		return nil, err
	}
	return readChanges(db, tail, args...)
}

func (s *Store) ExitChanges(ctx context.Context, id string) ([]ExitChange, error) {
	cutoff := s.now().Add(-ScoreRetention).UnixNano()
	if id != "" {
		return s.readExitChanges(ctx, "WHERE at_ns>=? AND id=?", cutoff, id)
	}
	return s.readExitChanges(ctx, "WHERE at_ns>=? ORDER BY at_ns DESC LIMIT 100", cutoff)
}

func (s *Store) DueExitChanges(ctx context.Context) ([]ExitChange, error) {
	now := s.now()
	return s.readExitChanges(ctx, "WHERE due_ns>0 AND due_ns<=? AND at_ns>=? ORDER BY due_ns LIMIT 16", now.UnixNano(), now.Add(-24*time.Hour).UnixNano())
}

// Claim before dispatch, so concurrent consumers and later daemon launches
// do not submit the same incident. The bounded sender rearms failed deliveries.
func (s *Store) ClaimExitChange(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		return false, err
	}
	defer closeAnalytics(db)
	return execChanged(db, "UPDATE exit_changes SET due_ns=0, attempts=attempts+1 WHERE id=? AND due_ns>0 AND due_ns<=?", id, s.now().UnixNano())
}

func (s *Store) RetryExitChange(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		return err
	}
	defer closeAnalytics(db)
	_, err = execChanged(db, "UPDATE exit_changes SET due_ns=? WHERE id=? AND due_ns=0 AND attempts<3", s.now().Add(5*time.Minute).UnixNano(), id)
	return err
}

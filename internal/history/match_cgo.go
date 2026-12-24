//go:build cgo

package history

/*
#include <sqlite3.h>
*/
import "C"

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Additive v1 schema, created only on the first opted-in MATCH delta. The
// compact JSON key contains exactly MatchPeer, never the controller response.
const matchSchema = `CREATE TABLE IF NOT EXISTS route_matches (
 route_key TEXT NOT NULL, start_ns INTEGER NOT NULL, peer TEXT NOT NULL,
 down INTEGER NOT NULL CHECK(typeof(down)='integer' AND down>=0),
 up INTEGER NOT NULL CHECK(typeof(up)='integer' AND up>=0),
 connections INTEGER NOT NULL CHECK(typeof(connections)='integer' AND connections>=0),
 PRIMARY KEY(route_key,start_ns,peer)
);
CREATE INDEX IF NOT EXISTS route_matches_age ON route_matches(start_ns);`

func insertMatches(ctx context.Context, db *C.sqlite3, rows []matchRecord, now time.Time) error {
	if err := execSQL(db, matchSchema); err != nil {
		return err
	}
	stmt, err := prepare(db, `INSERT INTO route_matches(route_key,start_ns,peer,down,up,connections)
 VALUES(?,?,?,?,?,?) ON CONFLICT(route_key,start_ns,peer) DO UPDATE SET
 down=down+excluded.down, up=up+excluded.up, connections=connections+excluded.connections`)
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)
	cutoff := now.Add(-MatchRetention).UnixNano()
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.Start < cutoff {
			continue
		}
		if err := bind(stmt, r.Key, r.Start, r.Peer, r.Down, r.Up, r.Connections); err != nil {
			return err
		}
		if code := C.sqlite3_step(stmt); code != C.SQLITE_DONE {
			return sqliteError(db, "write MATCH history", code)
		}
		C.sqlite3_reset(stmt)
	}
	return nil
}

// Cleanup is independent of active connections and recording preferences.
// Never create an analytics file for a disabled feature.
func (s *Store) PruneMatchHistory(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db, exists, err := s.openAnalytics(false)
	if err != nil || !exists {
		return err
	}
	present, err := analyticsTableExists(db, "route_matches")
	if err != nil || !present {
		closeAnalytics(db)
		return err
	}
	cutoff := s.now().Add(-MatchRetention).UnixNano()
	stale, err := queryInteger(db, "SELECT EXISTS(SELECT 1 FROM route_matches WHERE start_ns < ?)", cutoff)
	closeAnalytics(db)
	if err != nil || stale == 0 {
		return err
	}
	db, _, err = s.openAnalytics(true)
	if err != nil {
		return err
	}
	defer closeAnalytics(db)
	if err := execSQL(db, "PRAGMA secure_delete=ON;"); err != nil {
		return err
	}
	return withAnalyticsTransaction(ctx, db, func() error {
		_, err := execChanged(db, "DELETE FROM route_matches WHERE start_ns < ?", cutoff)
		return err
	})
}

// MatchHistory is an explicit, route-scoped read. The rolling cutoff also
// applies while the daemon was offline, before the next maintenance pass.
func (s *Store) MatchHistory(ctx context.Context, key string, since, until time.Time, offset, limit int) (MatchPage, error) {
	var page MatchPage
	if err := ctx.Err(); err != nil {
		return page, err
	}
	if _, err := hex.DecodeString(key); len(key) != 32 || err != nil || offset < 0 || limit < 1 || limit > 100 || until.IsZero() || since.IsZero() || until.Before(since) {
		return page, errors.New("invalid MATCH history query")
	}
	if cutoff := s.now().Add(-MatchRetention); since.Before(cutoff) {
		since = cutoff
	}
	if !since.Before(until) {
		return page, nil
	}
	db, exists, err := s.openAnalytics(false)
	if err != nil || !exists {
		return page, err
	}
	defer closeAnalytics(db)
	if ok, err := analyticsTableExists(db, "route_matches"); err != nil || !ok {
		return page, err
	}
	if err := execSQL(db, "PRAGMA temp_store=MEMORY;"); err != nil {
		return page, err
	}
	stmt, err := prepare(db, `WITH targets AS (
 SELECT peer,MIN(start_ns) first_at,MAX(start_ns) last_at,SUM(down) d,SUM(up) u,SUM(connections) n
 FROM route_matches WHERE route_key=? AND start_ns>=? AND start_ns<? GROUP BY peer
 )
 SELECT peer,first_at,last_at,d,u,n,COUNT(*) OVER(),SUM(d) OVER(),SUM(u) OVER(),SUM(n) OVER()
 FROM targets ORDER BY d+u DESC,last_at DESC,peer LIMIT ? OFFSET ?`)
	if err != nil {
		return page, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, key, since.UnixNano(), until.UnixNano(), limit, offset); err != nil {
		return page, err
	}
	number := func(i C.int) int64 { return int64(C.sqlite3_column_int64(stmt, i)) }
	for {
		if err := ctx.Err(); err != nil {
			return MatchPage{}, err
		}
		switch code := C.sqlite3_step(stmt); code {
		case C.SQLITE_DONE:
			return page, nil
		case C.SQLITE_ROW:
			var item MatchItem
			if err := json.Unmarshal(columnBytes(stmt, 0), &item.MatchPeer); err != nil {
				return MatchPage{}, errors.New("invalid MATCH history record")
			}
			item.First, item.Last = time.Unix(0, number(1)).UTC(), time.Unix(0, number(2)).UTC()
			item.DownloadBytes, item.UploadBytes, item.Connections = number(3), number(4), number(5)
			page.Total, page.DownloadBytes, page.UploadBytes, page.Connections = int(number(6)), number(7), number(8), number(9)
			page.Items = append(page.Items, item)
		default:
			return MatchPage{}, sqliteError(db, "read MATCH history", code)
		}
	}
}

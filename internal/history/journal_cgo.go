//go:build cgo

package history

/*
#cgo darwin LDFLAGS: -lsqlite3
#cgo linux LDFLAGS: -lsqlite3
#include <stdlib.h>
#include <sqlite3.h>

static int mi_bind_text(sqlite3_stmt *stmt, int index, const char *value, int size) {
	return sqlite3_bind_text(stmt, index, value, size, SQLITE_TRANSIENT);
}

static int mi_bind_blob(sqlite3_stmt *stmt, int index, const void *value, int size) {
	return sqlite3_bind_blob(stmt, index, value, size, SQLITE_TRANSIENT);
}
*/
import "C"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"
	"unsafe"
)

const analyticsVersion = 1

const exitObservationSchema = "CREATE TABLE IF NOT EXISTS exit_observations (" +
	"group_name TEXT NOT NULL, chain TEXT NOT NULL, node TEXT NOT NULL, at_ns INTEGER NOT NULL," +
	"ip TEXT NOT NULL, country TEXT NOT NULL, colo TEXT NOT NULL, warp TEXT NOT NULL," +
	"PRIMARY KEY(group_name, chain, node));" +
	"CREATE INDEX IF NOT EXISTS exit_observations_at ON exit_observations(at_ns DESC);"

// Keep supplemental observations out of the original exit table. These
// triggers track IP continuity for both current and legacy daemon writes.
const googleRegionObservationSchema = `CREATE TABLE IF NOT EXISTS google_region_observations (
	group_name TEXT NOT NULL, chain TEXT NOT NULL, node TEXT NOT NULL, ip TEXT NOT NULL,
	at_ns INTEGER NOT NULL, country TEXT NOT NULL, status TEXT NOT NULL, reason TEXT NOT NULL,
	PRIMARY KEY(group_name, chain, node)
);
CREATE TABLE IF NOT EXISTS exit_address_since (
	group_name TEXT NOT NULL, chain TEXT NOT NULL, node TEXT NOT NULL, since_ns INTEGER NOT NULL,
	PRIMARY KEY(group_name, chain, node)
);
CREATE TRIGGER IF NOT EXISTS track_exit_address_on_insert
AFTER INSERT ON exit_observations
BEGIN
	INSERT INTO exit_address_since(group_name, chain, node, since_ns)
	VALUES(new.group_name, new.chain, new.node, new.at_ns);
END;
CREATE TRIGGER IF NOT EXISTS track_exit_address_on_update
AFTER UPDATE ON exit_observations
BEGIN
	INSERT INTO exit_address_since(group_name, chain, node, since_ns)
	VALUES(new.group_name, new.chain, new.node, CASE WHEN old.ip = new.ip THEN old.at_ns ELSE new.at_ns END)
	ON CONFLICT(group_name, chain, node) DO UPDATE SET since_ns=excluded.since_ns WHERE old.ip <> new.ip;
	DELETE FROM google_region_observations
	WHERE old.ip <> new.ip AND group_name=old.group_name AND chain=old.chain AND node=old.node;
END;
CREATE TRIGGER IF NOT EXISTS remove_exit_address_on_delete
AFTER DELETE ON exit_observations
BEGIN
	DELETE FROM exit_address_since WHERE group_name=old.group_name AND chain=old.chain AND node=old.node;
	DELETE FROM google_region_observations WHERE group_name=old.group_name AND chain=old.chain AND node=old.node;
END;`

const analyticsSchema = "CREATE TABLE IF NOT EXISTS decisions (id TEXT PRIMARY KEY NOT NULL, at_ns INTEGER NOT NULL, document BLOB NOT NULL);" +
	"CREATE INDEX IF NOT EXISTS decisions_at ON decisions(at_ns DESC);" +
	"CREATE TABLE IF NOT EXISTS route_ingest (source_id TEXT PRIMARY KEY NOT NULL, at_ns INTEGER NOT NULL, digest BLOB NOT NULL);" +
	"CREATE INDEX IF NOT EXISTS route_ingest_at ON route_ingest(at_ns);" +
	"CREATE TABLE IF NOT EXISTS route_buckets (" +
	"start_ns INTEGER NOT NULL, entry TEXT NOT NULL, exit TEXT NOT NULL, region_source TEXT NOT NULL, target TEXT NOT NULL, chain TEXT NOT NULL," +
	"download_bytes INTEGER NOT NULL CHECK(download_bytes >= 0)," +
	"upload_bytes INTEGER NOT NULL CHECK(upload_bytes >= 0)," +
	"connections INTEGER NOT NULL CHECK(connections >= 0)," +
	"PRIMARY KEY(start_ns, entry, exit, region_source, target, chain));" +
	"CREATE INDEX IF NOT EXISTS route_buckets_start ON route_buckets(start_ns);" +
	exitObservationSchema +
	"PRAGMA user_version = 1;"

func (s *Store) RecordExit(ctx context.Context, observation ExitObservation) error {
	return s.RecordExitFrom(ctx, observation, ScoreManual)
}

func (s *Store) RecordExitFrom(ctx context.Context, observation ExitObservation, source string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	observation, err := normalizeExitObservation(observation)
	if err != nil {
		return err
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		return err
	}
	defer C.sqlite3_close(db)
	return withAnalyticsTransaction(ctx, db, func() error {
		// This additive table deliberately keeps user_version at 1. An older
		// daemon can continue using decisions and route buckets in the same DB.
		if err := execSQL(db, exitObservationSchema+googleRegionObservationSchema); err != nil {
			return err
		}
		if err := ensureScores(ctx, db, s.now()); err != nil {
			return err
		}
		// Compare the verified physical member across direct and front aliases.
		// A chain's final address belongs to its own path.
		previous, err := readExitRows(ctx, db, " WHERE e.node=? AND e.chain=? ORDER BY e.at_ns DESC LIMIT 1", observation.Node, observation.Chain)
		if err != nil {
			return err
		}
		query := "INSERT INTO exit_observations(group_name, chain, node, at_ns, ip, country, colo, warp) " +
			"VALUES(?, ?, ?, ?, ?, ?, ?, ?) " +
			"ON CONFLICT(group_name, chain, node) DO UPDATE SET " +
			"at_ns=excluded.at_ns, ip=excluded.ip, country=excluded.country, colo=excluded.colo, warp=excluded.warp " +
			"WHERE excluded.at_ns > exit_observations.at_ns OR " +
			"(excluded.at_ns = exit_observations.at_ns AND " +
			"(excluded.ip, excluded.country, excluded.colo, excluded.warp) > " +
			"(exit_observations.ip, exit_observations.country, exit_observations.colo, exit_observations.warp))"
		if _, err := execChanged(db, query, observation.Group, observation.Chain, observation.Node,
			observation.At.UnixNano(), observation.IP, observation.Country, observation.Colo, observation.Warp); err != nil {
			return err
		}
		if _, err := execChanged(db, "DELETE FROM exit_observations WHERE rowid IN ("+
			"SELECT rowid FROM exit_observations ORDER BY at_ns DESC, group_name DESC, chain DESC, node DESC "+
			"LIMIT -1 OFFSET ?)", int64(exitObservationRetention)); err != nil {
			return err
		}
		if observation.Google != nil {
			if err := recordGoogleRegionObservation(db, observation); err != nil {
				return err
			}
		}
		if err := insertScore(db, scoreExit(observation, source), s.now()); err != nil {
			return err
		}
		if len(previous) == 1 {
			return journalExitChange(db, ExitChangeMember{Previous: previous[0], Current: observation, Source: source}, s.now())
		}
		return nil
	})
}

func recordGoogleRegionObservation(db *C.sqlite3, observation ExitObservation) error {
	// A newer same-IP Cloudflare trace can commit while the Google request is
	// running. Accept the paired trace from the same continuous address. Before
	// tracking a legacy row, its latest trace is the earliest evidence available.
	google := observation.Google
	matches, err := queryInteger(db, `SELECT COUNT(*) FROM exit_observations AS e
		LEFT JOIN exit_address_since AS a ON e.group_name=a.group_name AND e.chain=a.chain AND e.node=a.node
		WHERE e.group_name=? AND e.chain=? AND e.node=? AND e.ip=?
		AND COALESCE(a.since_ns, e.at_ns) <= ?`,
		observation.Group, observation.Chain, observation.Node, observation.IP,
		min(observation.At.UnixNano(), google.At.UnixNano()))
	if err != nil {
		return err
	}
	if matches != 1 {
		return ErrGoogleRegionSuperseded
	}
	changed, err := execChanged(db, `INSERT INTO google_region_observations(group_name, chain, node, ip, at_ns, country, status, reason)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(group_name, chain, node) DO UPDATE SET
			at_ns=excluded.at_ns, country=excluded.country, status=excluded.status, reason=excluded.reason
		WHERE excluded.at_ns > google_region_observations.at_ns OR
			(excluded.at_ns = google_region_observations.at_ns AND
			(excluded.country, excluded.reason) > (google_region_observations.country, google_region_observations.reason))`,
		observation.Group, observation.Chain, observation.Node, observation.IP,
		google.At.UnixNano(), google.Country, google.Status, google.Reason)
	if err != nil || changed {
		return err
	}
	// An idempotent retry or a more recent equivalent reading is already
	// visible. Report a conflict if the caller's result would not be readable.
	equivalent, err := queryInteger(db, `SELECT COUNT(*) FROM google_region_observations
		WHERE group_name=? AND chain=? AND node=? AND ip=? AND at_ns>=? AND country=? AND status=? AND reason=?`,
		observation.Group, observation.Chain, observation.Node, observation.IP,
		google.At.UnixNano(), google.Country, google.Status, google.Reason)
	if err != nil {
		return err
	}
	if equivalent != 1 {
		return ErrGoogleRegionSuperseded
	}
	return nil
}

func (s *Store) LatestExits(ctx context.Context) ([]ExitObservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, exists, err := s.openAnalytics(false)
	if err != nil || !exists {
		return nil, err
	}
	defer C.sqlite3_close(db)
	return readLatestExits(ctx, db)
}

func readLatestExits(ctx context.Context, db *C.sqlite3) ([]ExitObservation, error) {
	return readExitRows(ctx, db, " ORDER BY e.group_name, e.chain, e.node")
}

func readExitRows(ctx context.Context, db *C.sqlite3, tail string, args ...any) ([]ExitObservation, error) {
	hasTable, err := analyticsTableExists(db, "exit_observations")
	if err != nil || !hasTable {
		return nil, err
	}
	hasGoogleTable, err := analyticsTableExists(db, "google_region_observations")
	if err != nil {
		return nil, err
	}
	query := "SELECT e.group_name, e.chain, e.node, e.at_ns, e.ip, e.country, e.colo, e.warp"
	if hasGoogleTable {
		query += `, g.at_ns, g.country, g.status, g.reason FROM exit_observations AS e
			LEFT JOIN google_region_observations AS g
			ON e.group_name=g.group_name AND e.chain=g.chain AND e.node=g.node AND e.ip=g.ip`
	} else {
		query += " FROM exit_observations AS e"
	}
	stmt, err := prepare(db, query+tail)
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, args...); err != nil {
		return nil, err
	}
	result := make([]ExitObservation, 0)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch code := C.sqlite3_step(stmt); code {
		case C.SQLITE_DONE:
			return result, nil
		case C.SQLITE_ROW:
			observation := ExitObservation{
				Group: columnString(stmt, 0), Chain: columnString(stmt, 1), Node: columnString(stmt, 2),
				At: time.Unix(0, int64(C.sqlite3_column_int64(stmt, 3))).UTC(), IP: columnString(stmt, 4),
				Country: columnString(stmt, 5), Colo: columnString(stmt, 6), Warp: columnString(stmt, 7),
			}
			if hasGoogleTable && C.sqlite3_column_type(stmt, 8) != C.SQLITE_NULL {
				observation.Google = &GoogleRegionObservation{
					At:      time.Unix(0, int64(C.sqlite3_column_int64(stmt, 8))).UTC(),
					Country: columnString(stmt, 9), Status: columnString(stmt, 10), Reason: columnString(stmt, 11),
				}
			}
			observation, err := normalizeExitObservation(observation)
			if err != nil {
				return nil, fmt.Errorf("decode exit observation: %w", err)
			}
			result = append(result, observation)
		default:
			return nil, sqliteError(db, "read exit observations", code)
		}
	}
}

func (s *Store) RecordDecision(ctx context.Context, decision Decision) error {
	if decision.ID = strings.TrimSpace(decision.ID); decision.ID == "" {
		return errors.New("decision event id is missing")
	}
	if len(decision.ID) > 256 || strings.ContainsAny(decision.ID, "\r\n\x00") {
		return errors.New("decision event id is invalid")
	}
	if decision.At.IsZero() {
		return errors.New("decision event time is missing")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	decision.At = decision.At.UTC()
	document, err := json.Marshal(decision)
	if err != nil {
		return fmt.Errorf("encode decision event: %w", err)
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		return err
	}
	defer C.sqlite3_close(db)
	return withAnalyticsTransaction(ctx, db, func() error {
		inserted, err := execChanged(db,
			"INSERT OR IGNORE INTO decisions(id, at_ns, document) VALUES(?, ?, ?)",
			decision.ID, decision.At.UnixNano(), document)
		if err != nil {
			return err
		}
		if !inserted {
			existing, found, err := decisionDocument(db, decision.ID)
			if err != nil {
				return err
			}
			if !found || !bytes.Equal(existing, document) {
				return errors.New("decision event id conflicts with different content")
			}
		}
		_, err = execChanged(db, "DELETE FROM decisions WHERE id IN (SELECT id FROM decisions ORDER BY at_ns DESC, id DESC LIMIT -1 OFFSET ?)", int64(decisionRetention))
		return err
	})
}

func (s *Store) RecentDecisions(ctx context.Context, limit int) ([]Decision, error) {
	if limit < 0 {
		return nil, errors.New("decision limit cannot be negative")
	}
	if limit == 0 || limit > decisionRetention {
		limit = decisionRetention
	}
	return s.readDecisions(ctx, "SELECT document FROM decisions ORDER BY at_ns DESC, id DESC LIMIT ?", int64(limit))
}

// DecisionsBetween reads retained events in the inclusive interval, newest first.
func (s *Store) DecisionsBetween(ctx context.Context, from, to time.Time) ([]Decision, error) {
	return s.readDecisions(ctx, "SELECT document FROM decisions WHERE at_ns BETWEEN ? AND ? ORDER BY at_ns DESC, id DESC", from.UnixNano(), to.UnixNano())
}

func (s *Store) readDecisions(ctx context.Context, query string, args ...any) ([]Decision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, exists, err := s.openAnalytics(false)
	if err != nil || !exists {
		return nil, err
	}
	defer C.sqlite3_close(db)
	stmt, err := prepare(db, query)
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, args...); err != nil {
		return nil, err
	}
	result := make([]Decision, 0)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		code := C.sqlite3_step(stmt)
		if code == C.SQLITE_DONE {
			return result, nil
		}
		if code != C.SQLITE_ROW {
			return nil, sqliteError(db, "read decisions", code)
		}
		decision, err := decodeDecision(columnBytes(stmt, 0))
		if err != nil {
			return nil, err
		}
		result = append(result, decision)
	}
}

func (s *Store) DecisionByID(ctx context.Context, id string) (Decision, error) {
	if id = strings.TrimSpace(id); id == "" || len(id) > 256 || strings.ContainsAny(id, "\r\n\x00") {
		return Decision{}, ErrDecisionNotFound
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	db, exists, err := s.openAnalytics(false)
	if err != nil {
		return Decision{}, err
	}
	if !exists {
		return Decision{}, ErrDecisionNotFound
	}
	defer C.sqlite3_close(db)
	document, found, err := decisionDocument(db, id)
	if err != nil {
		return Decision{}, err
	}
	if !found {
		return Decision{}, ErrDecisionNotFound
	}
	return decodeDecision(document)
}

func (s *Store) addRouteBuckets(ctx context.Context, buckets []RouteBucket, matches []matchRecord, sourceID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	db, _, err := s.openAnalytics(true)
	if err != nil {
		return err
	}
	defer C.sqlite3_close(db)
	// Keep the legacy digest for polls with no detail. A replay with the
	// same byte totals but different destinations must still conflict.
	var payload any = buckets
	if len(matches) > 0 {
		payload = []any{buckets, matches}
	}
	document, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode route batch: %w", err)
	}
	digest := sha256.Sum256(document)
	return withAnalyticsTransaction(ctx, db, func() error {
		at := s.now().UTC()
		for _, bucket := range buckets {
			if bucket.Start.After(at) {
				at = bucket.Start
			}
		}
		inserted, err := execChanged(db, "INSERT OR IGNORE INTO route_ingest(source_id, at_ns, digest) VALUES(?, ?, ?)", sourceID, at.UnixNano(), digest[:])
		if err != nil {
			return err
		}
		if !inserted {
			existing, found, err := routeIngestDigest(db, sourceID)
			if err != nil {
				return err
			}
			if !found || !bytes.Equal(existing, digest[:]) {
				return errors.New("route bucket source id conflicts with different content")
			}
			return nil
		}
		for _, bucket := range buckets {
			entry := routeDimension(bucket.Entry)
			current, found, err := routeBucketByKey(db, bucket)
			if err != nil {
				return err
			}
			if found {
				if _, ok := safeCounterAdd(current.DownloadBytes, bucket.DownloadBytes); !ok {
					return errors.New("route download counter overflow")
				}
				if _, ok := safeCounterAdd(current.UploadBytes, bucket.UploadBytes); !ok {
					return errors.New("route upload counter overflow")
				}
				if _, ok := safeCounterAdd(current.Connections, bucket.Connections); !ok {
					return errors.New("route connection counter overflow")
				}
			}
			query := "INSERT INTO route_buckets(start_ns, entry, exit, region_source, target, chain, download_bytes, upload_bytes, connections) " +
				"VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?) " +
				"ON CONFLICT(start_ns, entry, exit, region_source, target, chain) DO UPDATE SET " +
				"download_bytes = download_bytes + excluded.download_bytes, " +
				"upload_bytes = upload_bytes + excluded.upload_bytes, " +
				"connections = connections + excluded.connections"
			if _, err := execChanged(db, query,
				bucket.Start.UnixNano(), entry, bucket.Exit, bucket.RegionSource, bucket.Target, bucket.Chain,
				bucket.DownloadBytes, bucket.UploadBytes, bucket.Connections); err != nil {
				return err
			}
		}
		if len(matches) > 0 {
			if err := insertMatches(ctx, db, matches, s.now()); err != nil {
				return err
			}
		}
		cutoff := s.now().UTC().Add(-routeRetention).UnixNano()
		if _, err := execChanged(db, "DELETE FROM route_buckets WHERE start_ns < ?", cutoff); err != nil {
			return err
		}
		_, err = execChanged(db, "DELETE FROM route_ingest WHERE at_ns < ?", cutoff)
		return err
	})
}

func (s *Store) routeBuckets(ctx context.Context, since, until time.Time, interval RouteInterval) ([]RouteBucket, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, exists, err := s.openAnalytics(false)
	if err != nil || !exists {
		return nil, err
	}
	defer C.sqlite3_close(db)
	width := int64(time.Minute)
	switch interval {
	case RouteHour:
		width = int64(time.Hour)
	case RouteDay:
		width = int64(24 * time.Hour)
	}
	timeExpression := "(start_ns / ?) * ?"
	args := []any{width, width}
	if interval == RoutePeriod {
		timeExpression = "?"
		args = []any{since.UnixNano()}
	}
	query := "SELECT " + timeExpression + ", entry, exit, region_source, target, chain, " +
		"SUM(download_bytes), SUM(upload_bytes), SUM(connections) FROM route_buckets"
	var predicates []string
	if !since.IsZero() {
		predicates = append(predicates, "start_ns >= ?")
		args = append(args, since.UnixNano())
	}
	if !until.IsZero() {
		predicates = append(predicates, "start_ns < ?")
		args = append(args, until.UnixNano())
	}
	if len(predicates) > 0 {
		query += " WHERE " + strings.Join(predicates, " AND ")
	}
	query += " GROUP BY 1, 2, exit, region_source, target, chain ORDER BY 1, 2, exit, region_source, target, chain"
	stmt, err := prepare(db, query)
	if err != nil {
		return nil, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, args...); err != nil {
		return nil, err
	}
	var result []RouteBucket
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		code := C.sqlite3_step(stmt)
		if code == C.SQLITE_DONE {
			return result, nil
		}
		if code != C.SQLITE_ROW {
			return nil, sqliteError(db, "read route buckets", code)
		}
		result = append(result, RouteBucket{
			Start:         time.Unix(0, int64(C.sqlite3_column_int64(stmt, 0))).UTC(),
			Entry:         columnString(stmt, 1),
			Exit:          columnString(stmt, 2),
			RegionSource:  columnString(stmt, 3),
			Target:        columnString(stmt, 4),
			Chain:         columnString(stmt, 5),
			DownloadBytes: int64(C.sqlite3_column_int64(stmt, 6)),
			UploadBytes:   int64(C.sqlite3_column_int64(stmt, 7)),
			Connections:   int64(C.sqlite3_column_int64(stmt, 8)),
		})
	}
}

func (s *Store) openAnalytics(write bool) (*C.sqlite3, bool, error) {
	path := s.analyticsPath()
	if !write {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		} else if err != nil {
			return nil, false, fmt.Errorf("stat analytics database: %w", err)
		}
	} else {
		if err := s.ensureDir(); err != nil {
			return nil, false, err
		}
		created, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			if err := created.Close(); err != nil {
				return nil, false, fmt.Errorf("close new analytics database: %w", err)
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, false, fmt.Errorf("create analytics database: %w", err)
		}
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	flags := C.int(C.SQLITE_OPEN_READONLY | C.SQLITE_OPEN_FULLMUTEX)
	if write {
		flags = C.SQLITE_OPEN_READWRITE | C.SQLITE_OPEN_CREATE | C.SQLITE_OPEN_FULLMUTEX
	}
	var db *C.sqlite3
	if code := C.sqlite3_open_v2(cpath, &db, flags, nil); code != C.SQLITE_OK {
		err := sqliteError(db, "open analytics database", code)
		if db != nil {
			C.sqlite3_close(db)
		}
		return nil, false, err
	}
	C.sqlite3_extended_result_codes(db, 1)
	C.sqlite3_busy_timeout(db, 2500)
	if write {
		if err := execSQL(db, "PRAGMA synchronous=FULL;"); err != nil {
			C.sqlite3_close(db)
			return nil, false, err
		}
	}
	version, err := queryInteger(db, "PRAGMA user_version")
	if err != nil {
		C.sqlite3_close(db)
		return nil, false, err
	}
	if version == 0 && write {
		if err := withAnalyticsTransaction(context.Background(), db, func() error {
			current, err := queryInteger(db, "PRAGMA user_version")
			if err != nil {
				return err
			}
			if current == analyticsVersion {
				return nil
			}
			if current != 0 {
				return fmt.Errorf("unsupported analytics database version %d", current)
			}
			tables, err := queryInteger(db, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
			if err != nil {
				return err
			}
			if tables != 0 {
				return errors.New("analytics database has an unversioned schema")
			}
			return execSQL(db, analyticsSchema)
		}); err != nil {
			C.sqlite3_close(db)
			return nil, false, err
		}
		version = analyticsVersion
	}
	if version != analyticsVersion {
		C.sqlite3_close(db)
		return nil, false, fmt.Errorf("unsupported analytics database version %d", version)
	}
	return db, true, nil
}

func withAnalyticsTransaction(ctx context.Context, db *C.sqlite3, fn func() error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := execSQL(db, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = execSQL(db, "ROLLBACK")
		}
	}()
	if err := fn(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := execSQL(db, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func decisionDocument(db *C.sqlite3, id string) ([]byte, bool, error) {
	stmt, err := prepare(db, "SELECT document FROM decisions WHERE id = ?")
	if err != nil {
		return nil, false, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, id); err != nil {
		return nil, false, err
	}
	switch code := C.sqlite3_step(stmt); code {
	case C.SQLITE_ROW:
		return columnBytes(stmt, 0), true, nil
	case C.SQLITE_DONE:
		return nil, false, nil
	default:
		return nil, false, sqliteError(db, "read decision event", code)
	}
}

func routeBucketByKey(db *C.sqlite3, bucket RouteBucket) (RouteBucket, bool, error) {
	query := "SELECT download_bytes, upload_bytes, connections FROM route_buckets " +
		"WHERE start_ns = ? AND entry = ? AND exit = ? AND region_source = ? AND target = ? AND chain = ?"
	stmt, err := prepare(db, query)
	if err != nil {
		return RouteBucket{}, false, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, bucket.Start.UnixNano(), routeDimension(bucket.Entry), bucket.Exit, bucket.RegionSource, bucket.Target, bucket.Chain); err != nil {
		return RouteBucket{}, false, err
	}
	switch code := C.sqlite3_step(stmt); code {
	case C.SQLITE_ROW:
		return RouteBucket{
			DownloadBytes: int64(C.sqlite3_column_int64(stmt, 0)),
			UploadBytes:   int64(C.sqlite3_column_int64(stmt, 1)),
			Connections:   int64(C.sqlite3_column_int64(stmt, 2)),
		}, true, nil
	case C.SQLITE_DONE:
		return RouteBucket{}, false, nil
	default:
		return RouteBucket{}, false, sqliteError(db, "read route bucket", code)
	}
}

func routeIngestDigest(db *C.sqlite3, sourceID string) ([]byte, bool, error) {
	stmt, err := prepare(db, "SELECT digest FROM route_ingest WHERE source_id = ?")
	if err != nil {
		return nil, false, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, sourceID); err != nil {
		return nil, false, err
	}
	switch code := C.sqlite3_step(stmt); code {
	case C.SQLITE_ROW:
		return columnBytes(stmt, 0), true, nil
	case C.SQLITE_DONE:
		return nil, false, nil
	default:
		return nil, false, sqliteError(db, "read route ingest", code)
	}
}

func decodeDecision(document []byte) (Decision, error) {
	var decision Decision
	decoder := json.NewDecoder(bytes.NewReader(document))
	if err := decoder.Decode(&decision); err != nil {
		return Decision{}, fmt.Errorf("decode decision event: %w", err)
	}
	if decision.ID == "" || decision.At.IsZero() {
		return Decision{}, errors.New("decode decision event: incomplete record")
	}
	return decision, nil
}

func queryInteger(db *C.sqlite3, query string, args ...any) (int, error) {
	stmt, err := prepare(db, query)
	if err != nil {
		return 0, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, args...); err != nil {
		return 0, err
	}
	if code := C.sqlite3_step(stmt); code != C.SQLITE_ROW {
		return 0, sqliteError(db, "read analytics metadata", code)
	}
	return int(C.sqlite3_column_int(stmt, 0)), nil
}

func analyticsTableExists(db *C.sqlite3, name string) (bool, error) {
	stmt, err := prepare(db, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?")
	if err != nil {
		return false, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, name); err != nil {
		return false, err
	}
	if code := C.sqlite3_step(stmt); code != C.SQLITE_ROW {
		return false, sqliteError(db, "read analytics schema", code)
	}
	return C.sqlite3_column_int(stmt, 0) == 1, nil
}

func execSQL(db *C.sqlite3, query string) error {
	cquery := C.CString(query)
	defer C.free(unsafe.Pointer(cquery))
	var message *C.char
	if code := C.sqlite3_exec(db, cquery, nil, nil, &message); code != C.SQLITE_OK {
		var detail string
		if message != nil {
			detail = C.GoString(message)
			C.sqlite3_free(unsafe.Pointer(message))
		}
		if detail == "" {
			return sqliteError(db, "execute analytics query", code)
		}
		return fmt.Errorf("execute analytics query: %s", detail)
	}
	return nil
}

func execChanged(db *C.sqlite3, query string, args ...any) (bool, error) {
	stmt, err := prepare(db, query)
	if err != nil {
		return false, err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, args...); err != nil {
		return false, err
	}
	if code := C.sqlite3_step(stmt); code != C.SQLITE_DONE {
		return false, sqliteError(db, "write analytics database", code)
	}
	return C.sqlite3_changes(db) > 0, nil
}

func prepare(db *C.sqlite3, query string) (*C.sqlite3_stmt, error) {
	cquery := C.CString(query)
	defer C.free(unsafe.Pointer(cquery))
	var stmt *C.sqlite3_stmt
	if code := C.sqlite3_prepare_v2(db, cquery, -1, &stmt, nil); code != C.SQLITE_OK {
		return nil, sqliteError(db, "prepare analytics query", code)
	}
	return stmt, nil
}

func bind(stmt *C.sqlite3_stmt, args ...any) error {
	for index, value := range args {
		position := C.int(index + 1)
		var code C.int
		switch typed := value.(type) {
		case string:
			cvalue := C.CString(typed)
			code = C.mi_bind_text(stmt, position, cvalue, C.int(len(typed)))
			C.free(unsafe.Pointer(cvalue))
		case int:
			code = C.sqlite3_bind_int64(stmt, position, C.sqlite3_int64(typed))
		case int64:
			code = C.sqlite3_bind_int64(stmt, position, C.sqlite3_int64(typed))
		case []byte:
			if len(typed) == 0 {
				code = C.mi_bind_blob(stmt, position, nil, 0)
			} else {
				code = C.mi_bind_blob(stmt, position, unsafe.Pointer(&typed[0]), C.int(len(typed)))
			}
		default:
			return fmt.Errorf("unsupported analytics argument %T", value)
		}
		if code != C.SQLITE_OK {
			return fmt.Errorf("bind analytics argument %d: sqlite code %d", index+1, int(code))
		}
	}
	return nil
}

func columnBytes(stmt *C.sqlite3_stmt, column C.int) []byte {
	size := C.sqlite3_column_bytes(stmt, column)
	if size == 0 {
		return []byte{}
	}
	return C.GoBytes(C.sqlite3_column_blob(stmt, column), size)
}

func columnString(stmt *C.sqlite3_stmt, column C.int) string {
	return string(columnBytes(stmt, column))
}

func sqliteError(db *C.sqlite3, operation string, code C.int) error {
	if db == nil {
		return fmt.Errorf("%s: sqlite code %d", operation, int(code))
	}
	return fmt.Errorf("%s: %s (sqlite code %d)", operation, C.GoString(C.sqlite3_errmsg(db)), int(code))
}

func safeCounterAdd(left, right int64) (int64, bool) {
	if right > 0 && left > math.MaxInt64-right {
		return 0, false
	}
	return left + right, true
}

func closeAnalytics(db *C.sqlite3) { C.sqlite3_close(db) }

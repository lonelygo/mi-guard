//go:build cgo

package history

/*
#include <sqlite3.h>
*/
import "C"

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lonelygo/mi-guard/internal/model"
)

// Optional analytics. The budget ledger remains readable by older versions.
const downloadEntrySchema = `CREATE TABLE IF NOT EXISTS download_entries (
 at_ns INTEGER NOT NULL, sample_id TEXT NOT NULL, peers BLOB NOT NULL,
 PRIMARY KEY(at_ns,sample_id)
) WITHOUT ROWID;`

// Only an exact match with a settled, successful direct download can carry
// these peers. Never join by node alone or find a nearby sample in time.
func downloadID(s model.Sample) string {
	if s.At.IsZero() || s.Node == "" || s.Scope != "front" || !s.Profile.Known() || s.Mbps <= 0 || s.Failures != 0 || s.Error != "" {
		return ""
	}
	switch s.Kind {
	case "bench", "quick", "confirm", "sweep":
		key := fmt.Sprintf("%d/%q/%q/%q/%d/%d/%q", s.At.UnixNano(), s.Node, s.Provider, s.Kind, s.Profile.Streams, s.Profile.TotalBytes, s.Profile.Target)
		return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	}
	return ""
}

func validPeers(peers []string, streams int) bool {
	if len(peers) != streams {
		return false
	}
	for _, ip := range peers {
		if canonical, ok := model.CanonicalPublicIP(ip); !ok || canonical != ip {
			return false
		}
	}
	return true
}

func (s *Store) RecordDownloadEntries(ctx context.Context, sample model.Sample) error {
	id := downloadID(sample)
	if id == "" || !validPeers(sample.EntryIPs[:sample.Profile.Streams], sample.Profile.Streams) {
		return errors.New("invalid download peers")
	}
	if sample.At.Before(s.now().Add(-ScoreRetention)) {
		return nil
	}
	raw, err := json.Marshal(sample.EntryIPs[:sample.Profile.Streams])
	if err != nil {
		return err
	}
	return s.writeScores(ctx, func(db *C.sqlite3) error {
		_, err := execChanged(db, "INSERT OR IGNORE INTO download_entries VALUES(?,?,?)", sample.At.UnixNano(), id, raw)
		return err
	})
}

// LoadDownloadEntries annotates a private copy of the ledger for presentation.
// Missing data (including pre-upgrade samples) is an ordinary unknown.
func (s *Store) LoadDownloadEntries(ctx context.Context, samples []model.Sample) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cutoff := s.now().Add(-ScoreRetention).UnixNano()
	wanted := make(map[string]*model.Sample)
	for i := range samples {
		samples[i].EntryIPs = [model.MaxDownloadStreams]string{}
		if id := downloadID(samples[i]); id != "" && samples[i].At.UnixNano() >= cutoff {
			wanted[id] = &samples[i]
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	db, ok, err := s.openAnalytics(false)
	if err != nil || !ok {
		return err
	}
	defer closeAnalytics(db)
	if exists, err := analyticsTableExists(db, "download_entries"); err != nil || !exists {
		return err
	}
	stmt, err := prepare(db, "SELECT at_ns,sample_id,peers FROM download_entries WHERE at_ns>=?")
	if err != nil {
		return err
	}
	defer C.sqlite3_finalize(stmt)
	if err := bind(stmt, cutoff); err != nil {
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
			sample := wanted[columnString(stmt, 1)]
			if sample == nil || sample.At.UnixNano() != int64(C.sqlite3_column_int64(stmt, 0)) {
				continue
			}
			var peers []string
			if json.Unmarshal(columnBytes(stmt, 2), &peers) == nil && validPeers(peers, sample.Profile.Streams) {
				copy(sample.EntryIPs[:], peers)
			}
		default:
			return sqliteError(db, "read download peers", code)
		}
	}
}

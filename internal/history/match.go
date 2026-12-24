package history

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
)

const MatchRetention = 7 * 24 * time.Hour

// MatchKey names the displayed regional route, including the complete stored
// chain. A request for the pinned card need not put any host in argv.
func (b RouteBucket) MatchKey() string {
	entry, exit, target := routeCountry(b.Entry), RouteUnknown, routeCountry(b.Target)
	if b.RegionSource == RouteRegionConfigured {
		exit = routeCountry(b.Exit)
	} else if b.RegionSource == RouteRegionPeer && entry == RouteUnknown {
		entry = routeCountry(b.Exit)
	}
	key := sha256.Sum256([]byte(strings.Join([]string{routeDimension(b.Chain), entry, exit, target}, "\x00")))
	return hex.EncodeToString(key[:16])
}

// MatchPeer is an explicit allowlist. In particular there is no process path,
// rule payload, connection ID, source address or request content.
type MatchPeer struct {
	Destination string `json:"destination"`
	Resolved    string `json:"resolved,omitempty"`
	Application string `json:"application,omitempty"`
	Process     string `json:"process,omitempty"`
	Network     string `json:"network,omitempty"`
}

type MatchDelta struct {
	Start    time.Time
	RouteKey string
	MatchPeer
	DownloadBytes, UploadBytes, Connections int64
}

type MatchItem struct {
	MatchPeer
	First         time.Time `json:"first"`
	Last          time.Time `json:"last"`
	DownloadBytes int64     `json:"downloadBytes"`
	UploadBytes   int64     `json:"uploadBytes"`
	Connections   int64     `json:"connections"`
}

type MatchPage struct {
	Items         []MatchItem `json:"items"`
	Total         int         `json:"total"`
	DownloadBytes int64       `json:"downloadBytes"`
	UploadBytes   int64       `json:"uploadBytes"`
	Connections   int64       `json:"connections"`
}

type matchMinute struct {
	Key   string
	Start int64
}

type matchRecord struct {
	matchMinute
	Peer                  string
	Down, Up, Connections int64
}

// Validate the optional subset against the exact parent minute. Sort it
// before hashing because connection snapshots are maps with unstable order.
func normalizeMatches(buckets []RouteBucket, matches []MatchDelta) ([]matchRecord, error) {
	if len(matches) == 0 {
		return nil, nil
	}
	available := make(map[matchMinute]RouteBucket, len(buckets))
	for _, b := range buckets {
		k := matchMinute{b.MatchKey(), b.Start.UnixNano()}
		total := available[k]
		total.DownloadBytes += b.DownloadBytes
		total.UploadBytes += b.UploadBytes
		total.Connections += b.Connections
		available[k] = total
	}
	rows := make([]matchRecord, 0, len(matches))
	for _, m := range matches {
		k := matchMinute{m.RouteKey, m.Start.UTC().Truncate(time.Minute).UnixNano()}
		left, ok := available[k]
		if !ok || m.DownloadBytes < 0 || m.UploadBytes < 0 || m.Connections < 0 ||
			m.DownloadBytes > left.DownloadBytes || m.UploadBytes > left.UploadBytes || m.Connections > left.Connections {
			return nil, errors.New("MATCH counters outside parent route")
		}
		left.DownloadBytes -= m.DownloadBytes
		left.UploadBytes -= m.UploadBytes
		left.Connections -= m.Connections
		available[k] = left
		for _, field := range []string{m.Destination, m.Resolved, m.Application, m.Process, m.Network} {
			if len(field) > 270 || strings.ContainsAny(field, "/\\?#@") || strings.IndexFunc(field, unicode.IsControl) >= 0 {
				return nil, errors.New("invalid MATCH metadata")
			}
		}
		peer, err := json.Marshal(m.MatchPeer)
		if err != nil {
			return nil, err
		}
		rows = append(rows, matchRecord{k, string(peer), m.DownloadBytes, m.UploadBytes, m.Connections})
	}
	slices.SortFunc(rows, func(a, b matchRecord) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.Key, b.Key), strings.Compare(a.Peer, b.Peer),
			cmp.Compare(a.Down, b.Down), cmp.Compare(a.Up, b.Up), cmp.Compare(a.Connections, b.Connections))
	})
	return rows, nil
}

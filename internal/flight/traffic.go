// Package flight projects Mihomo's active connection snapshots into regional
// routes. Optional MATCH attribution expires separately from regional totals.
package flight

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
)

type source interface {
	ActiveTraffic(context.Context) (mihomo.TrafficSnapshot, error)
}
type route struct{ label, entry, via, provenance, target, hops, entryIP string }
type count struct{ up, down, connections int64 }
type reading struct {
	r route
	count
	start       time.Time
	sourceIndex int // position in this snapshot, without retaining destination metadata
}
type snapshot map[string]reading

type Monitor struct {
	core             source
	country          *countrySources
	names            map[string]string
	managed          []string
	directGroups     map[string]bool
	configuredFronts map[string]string
	explicitDB       bool
	recordMatches    bool
	geoCache         map[netip.Addr]string
}

func New(c config.Config, core source) *Monitor {
	var managed []string
	directGroups := make(map[string]bool)
	configuredFronts := make(map[string]string)
	for _, group := range c.Groups {
		managed = append(managed, group.Name)
		if group.Chain == "" {
			if group.Mode == config.GroupModeSelector && group.Name != "" {
				directGroups[group.Name] = true
			}
			continue
		}
		managed = append(managed, group.Chain)
		if group.Name == "" {
			continue
		}
		if existing, ok := configuredFronts[group.Chain]; !ok {
			configuredFronts[group.Chain] = group.Name
		} else if existing != group.Name {
			configuredFronts[group.Chain] = ""
		}
	}
	return &Monitor{
		core: core, country: discoverCountry(c.FlightMap.CountryDB, c.FlightMap.CoreRelativeCountryDB, c.Mihomo.ConfigPath),
		names: c.FlightMap.RouteRegions, explicitDB: c.FlightMap.CountryDB != "",
		recordMatches: c.FlightMap.MatchDetailsEnabled(),
		geoCache:      make(map[netip.Addr]string), managed: managed, directGroups: directGroups, configuredFronts: configuredFronts,
	}
}
func (m *Monitor) Close() { m.country.close() }

func (m *Monitor) locate(raw string) string {
	if m.country == nil || raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	ip, err := netip.ParseAddr(strings.Trim(raw, "[]"))
	if err != nil {
		return ""
	}
	if v, ok := m.geoCache[ip]; ok {
		return v
	}
	v := m.country.country(ip)
	if len(m.geoCache) >= 8192 {
		clear(m.geoCache)
	}
	m.geoCache[ip] = v
	return v
}

func projectedRoute(chains []string, detailed bool) route {
	if len(chains) == 0 {
		return route{label: "未注明线路"}
	}
	limit := len(chains)
	if !detailed {
		limit = min(limit, 12)
	}
	labels := make([]string, 0, limit)
	if limit < len(chains) {
		labels = append(labels, "…")
	}
	for i := limit - 1; i >= 0; i-- {
		labels = append(labels, cleanLabel(chains[i], detailed))
	}
	r := route{label: strings.Join(labels, " → ")}
	if detailed {
		// Exact hop boundaries survive even if a name contains the display arrow.
		r.hops = strings.Join(labels, "\x00")
	}
	return r
}

func cleanLabel(name string, detailed bool) string {
	if name == "" {
		return "未注明线路"
	}
	ipText := name
	if host, _, err := net.SplitHostPort(name); err == nil {
		ipText = host
	}
	privatePath := strings.Contains(name, "/") && (!detailed || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "~") ||
		strings.HasPrefix(name, ".") || strings.Contains(name, ":/") || strings.Contains(name, "//"))
	if _, err := netip.ParseAddr(strings.Trim(ipText, "[]")); err == nil || privatePath || strings.ContainsAny(name, "@\\?#") || len(name) > 256 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		hash := sha256.Sum256([]byte(name))
		return fmt.Sprintf("私有线路 · %x", hash[:5])
	}
	return name
}
func (m *Monitor) project(connections []mihomo.TrafficConnection, detailed bool) snapshot {
	out := make(snapshot, len(connections))
	for i := range connections {
		c := &connections[i]
		if c.ID == "" || c.Upload < 0 || c.Download < 0 {
			continue
		}
		var leaf string
		if len(c.Chains) > 0 {
			leaf = c.Chains[0]
		}
		r := projectedRoute(c.Chains, detailed)
		// The first chain entry is the outbound leaf. Prefer an explicit mapping
		// for it, followed by an explicit mapping of one of its enclosing groups.
		for _, name := range c.Chains {
			if code := m.names[name]; code != "" {
				r.via = code
				r.provenance = history.RouteRegionConfigured
				break
			}
		}
		for _, v := range c.Metadata.TargetCountries {
			if code := region(v); code != "" {
				if r.target != "" && code != r.target {
					r.target = ""
					break
				}
				r.target = code
			}
		}
		if r.target == "" {
			r.target = m.locate(c.Metadata.Destination)
		}
		switch strings.ToUpper(leaf) {
		case "DIRECT", "COMPATIBLE":
			if r.target == "" {
				r.target = m.locate(c.Metadata.Peer)
			}
		case "", "REJECT", "REJECT-DROP", "PASS", "DNS", "REJECTDROP":
		default:
			ip := model.PublicPeerIP(c.Metadata.Peer)
			r.entry = m.locate(ip)
			if detailed {
				r.entryIP = ip
			}
		}
		out[c.ID] = reading{r: r, count: count{up: c.Upload, down: c.Download, connections: 1}, start: c.Start, sourceIndex: i}
	}
	return out
}

func sum(totals map[route]count, r route, n count) {
	v := totals[r]
	v.up = addCounter(v.up, n.up)
	v.down = addCounter(v.down, n.down)
	v.connections = addCounter(v.connections, n.connections)
	totals[r] = v
}

func addCounter(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

// Traffic before the first observation, across an outage or before a counter
// reset cannot be attributed to this time window. Never replay it into history.
func (m *Monitor) pollDeltas(old, current snapshot, last, now time.Time, raw []mihomo.TrafficConnection) ([]history.RouteBucket, []history.MatchDelta) {
	if old == nil || !now.After(last) || now.Sub(last) > 3*pollInterval {
		return nil, nil
	}
	grouped := map[route]count{}
	var details []history.MatchDelta
	for id, next := range current {
		d := connectionDelta(old, id, next, last, now)
		if d == (count{}) {
			continue
		}
		sum(grouped, next.r, d)
		if !m.recordMatches || !businessMatch(&raw[next.sourceIndex]) {
			continue
		}
		details = append(details, history.MatchDelta{
			Start: now, RouteKey: next.r.bucket(now, d).MatchKey(), MatchPeer: matchPeer(&raw[next.sourceIndex]),
			UploadBytes: d.up, DownloadBytes: d.down, Connections: d.connections,
		})
	}
	out := make([]history.RouteBucket, 0, len(grouped))
	for r, n := range grouped {
		out = append(out, r.bucket(now, n))
	}
	return out, details
}

func (r route) bucket(now time.Time, n count) history.RouteBucket {
	return history.RouteBucket{
		Start: now, Entry: r.entry, Exit: r.via, RegionSource: r.provenance, Target: r.target,
		Chain: r.label, DownloadBytes: n.down, UploadBytes: n.up, Connections: n.connections,
	}
}

func connectionDelta(previous snapshot, id string, next reading, last, now time.Time) count {
	if before, ok := previous[id]; ok && before.start.Equal(next.start) {
		if next.up < before.up || next.down < before.down || before.r.hops != next.r.hops {
			return count{}
		}
		return count{up: next.up - before.up, down: next.down - before.down}
	}
	if !next.start.Before(last) && !next.start.After(now) {
		return next.count
	}
	return count{}
}

const pollInterval = 10 * time.Second

func (m *Monitor) Record(ctx context.Context, store *history.Store, logger *slog.Logger) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	m.collect(ctx, store, logger, ticker.C)
}

func (m *Monitor) collect(ctx context.Context, store *history.Store, logger *slog.Logger, ticks <-chan time.Time) {
	var previous snapshot
	var last time.Time
	var pending []history.RouteBucket
	var matches []history.MatchDelta
	var token string
	var lastWarning time.Time
	for {
		now := time.Now()
		if len(pending) == 0 {
			raw, err := m.core.ActiveTraffic(ctx)
			now = time.Now()
			if err != nil {
				previous = nil
			} else {
				cur := m.project(raw.Connections, false)
				pending, matches = m.pollDeltas(previous, cur, last, now, raw.Connections)
				previous, last = cur, now
				if len(pending) > 0 {
					token = rand.Text()
				}
			}
		}
		if len(pending) > 0 {
			if err := store.AddRoutePoll(ctx, pending, matches, token); err == nil {
				pending, matches = nil, nil
			} else if ctx.Err() == nil && time.Since(lastWarning) > time.Minute {
				logger.Warn("flight history write failed", "error", err)
				lastWarning = now
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

type place struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	CountryCode string `json:"countryCode"`
}

func placeFor(code string) *place {
	if region(code) == "" {
		return nil
	}
	return &place{code, code, code}
}

type pathRow struct {
	Chain         string `json:"chain"`
	Entry         *place `json:"entry,omitempty"`
	Exit          *place `json:"exit,omitempty"`
	Target        *place `json:"target,omitempty"`
	UploadBytes   int64  `json:"uploadBytes"`
	DownloadBytes int64  `json:"downloadBytes"`
}
type liveRow struct {
	pathRow
	ID              string        `json:"id"`
	Active          int64         `json:"activeConnections"`
	Hops            []string      `json:"hops,omitempty"`
	Recent          *volume       `json:"recent,omitempty"`
	ConfiguredFront string        `json:"configuredFront,omitempty"`
	ObservedExit    *observedExit `json:"observedExit,omitempty"`
	EntryIP         string        `json:"entryIP,omitempty"`
}
type pastRow struct {
	pathRow
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Connections int64     `json:"connections"`
	MatchKey    string    `json:"matchKey,omitempty"`
}
type Frame struct {
	GeneratedAt  time.Time     `json:"generatedAt"`
	Online       bool          `json:"online"`
	Live         []liveRow     `json:"live"`
	Buckets      []pastRow     `json:"buckets"`
	LiveError    string        `json:"liveError,omitempty"`
	HistoryError string        `json:"historyError,omitempty"`
	GeoNotice    string        `json:"geoNotice,omitempty"`
	Activity     *liveActivity `json:"activity,omitempty"`
}

func row(r route, n count) pathRow {
	p := pathRow{Chain: r.label, Entry: placeFor(r.entry), Target: placeFor(r.target), UploadBytes: n.up, DownloadBytes: n.down}
	if r.provenance == history.RouteRegionConfigured {
		p.Exit = placeFor(r.via)
	} else if r.provenance == history.RouteRegionPeer && p.Entry == nil {
		p.Entry = placeFor(r.via)
	}
	return p
}
func (m *Monitor) frame(ctx context.Context, session *liveSession) Frame {
	raw, err := m.core.ActiveTraffic(ctx)
	return m.projectFrame(time.Now(), raw, err, session)
}

func (m *Monitor) projectFrame(now time.Time, raw mihomo.TrafficSnapshot, err error, session *liveSession) Frame {
	f := Frame{GeneratedAt: now, Live: []liveRow{}, Buckets: []pastRow{}}
	if m.country == nil {
		if m.explicitDB {
			f.GeoNotice = "指定的地区库无法读取，Mihomo 配置目录中也没有可用的地区库。请在 flight_map.country_database 中填写本机国家地区库的完整路径。"
		} else {
			f.GeoNotice = "Mihomo 配置目录中没有可用的国家地区库。可在 flight_map.country_database 填写本机国家地区库的完整路径。"
		}
	} else if m.country.configuredUnavailable {
		f.GeoNotice = "指定的地区库无法读取，已改用 Mihomo 配置目录中的地区库。可检查 flight_map.country_database 的路径。"
	}
	if err != nil {
		f.LiveError = "暂时无法读取 Mihomo 的活跃连接。历史航线仍可查看。"
		if session != nil {
			session.previous = nil
		}
		return f
	}
	f.Online = true
	active := m.project(raw.Connections, session != nil)
	grouped := map[route]count{}
	configuredFronts := map[route]string{}
	for _, v := range active {
		sum(grouped, v.r, v.count)
		if session == nil {
			continue
		}
		front := ""
		if chains := raw.Connections[v.sourceIndex].Chains; len(chains) > 0 {
			front = m.configuredFronts[chains[0]]
		}
		if existing, seen := configuredFronts[v.r]; seen && existing != front {
			front = ""
		}
		configuredFronts[v.r] = front
	}
	var index map[route]int
	if session != nil {
		index = make(map[route]int, len(grouped))
	}
	for r, n := range grouped {
		if session != nil {
			index[r] = len(f.Live)
		}
		live := liveRow{pathRow: row(r, n), ID: routeID(r), Active: n.connections, EntryIP: r.entryIP}
		if front := configuredFronts[r]; front != "" {
			live.ConfiguredFront = cleanLabel(front, true)
		}
		f.Live = append(f.Live, live)
	}
	if session != nil {
		f.Activity = session.observe(now, raw, active, index, f.Live)
	}
	slices.SortFunc(f.Live, func(a, b liveRow) int { return strings.Compare(a.ID, b.ID) })
	return f
}

func routeID(r route) string {
	parts := []string{r.label, r.entry, r.via, r.provenance, r.target}
	if r.hops != "" {
		parts = append(parts, r.hops)
	}
	if r.entryIP != "" {
		parts = append(parts, "peer="+r.entryIP)
	}
	key := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(key[:12])
}

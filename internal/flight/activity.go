package flight

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lonelygo/mi-guard/internal/mihomo"
)

const liveInterval = time.Second

type volume struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

func (v volume) plus(other volume) volume {
	return volume{addCounter(v.Up, other.Up), addCounter(v.Down, other.Down)}
}

type linkUsage struct {
	Name     string `json:"name,omitempty"`
	Managed  bool   `json:"managed,omitempty"`
	Active   int    `json:"active"`
	Recent   volume `json:"recent"`   // bytes in the last contiguous interval
	Observed volume `json:"observed"` // bytes since opening this foreground session
}

type connectionDetail struct {
	ID                  string `json:"id"`
	RouteID             string `json:"routeID"`
	Destination         string `json:"destination"`
	ResolvedDestination string `json:"resolvedDestination,omitempty"`
	Network             string `json:"network,omitempty"`
	Process             string `json:"process,omitempty"`
	Application         string `json:"application,omitempty"`
	Rule                string `json:"rule,omitempty"`
	RuleGroup           string `json:"ruleGroup,omitempty"`
	Inbound             string `json:"inbound,omitempty"`
	Bytes               volume `json:"bytes"`
	Recent              volume `json:"recent"`
}

type liveActivity struct {
	Since           time.Time          `json:"since"`
	IntervalSeconds float64            `json:"intervalSeconds"`
	CoreMeter       bool               `json:"coreMeter"`
	Total           linkUsage          `json:"total"`
	Links           []linkUsage        `json:"links"`
	Connections     []connectionDetail `json:"connections"`
}

// No process or request identity survives between live snapshots.
// An observer belongs to a single foreground reader, never to the recorder.
type liveSession struct {
	since, last time.Time
	previous    snapshot
	core        *volume
	total       volume
	links       map[string]linkUsage
	exits       foregroundExits
}

func newLiveSession(managed []string) *liveSession {
	s := &liveSession{links: make(map[string]linkUsage)}
	for _, name := range managed {
		if name != "" {
			label := cleanLabel(name, true)
			s.links[label] = linkUsage{Name: label, Managed: true}
		}
	}
	return s
}

func (s *liveSession) observe(now time.Time, raw mihomo.TrafficSnapshot, current snapshot, index map[route]int, rows []liveRow) *liveActivity {
	if s.since.IsZero() {
		s.since = now
	}
	var meter *volume
	if raw.Upload != nil && raw.Download != nil && *raw.Upload >= 0 && *raw.Download >= 0 {
		meter = &volume{*raw.Upload, *raw.Download}
	}
	elapsed := now.Sub(s.last)
	continuous := s.previous != nil && elapsed > 0 && elapsed <= 4*liveInterval && (meter == nil) == (s.core == nil)
	if meter != nil && s.core != nil && (meter.Up < s.core.Up || meter.Down < s.core.Down) {
		continuous = false
	}
	a := &liveActivity{Since: s.since, CoreMeter: meter != nil, Connections: make([]connectionDetail, 0, len(current))}
	if continuous {
		a.IntervalSeconds = elapsed.Seconds()
	}
	for r, i := range index {
		if r.hops != "" {
			rows[i].Hops = strings.Split(r.hops, "\x00")
		}
		if continuous {
			rows[i].Recent = &volume{}
		}
	}
	for name, usage := range s.links {
		usage.Active, usage.Recent = 0, volume{}
		s.links[name] = usage
	}
	for id, v := range current {
		c := &raw.Connections[v.sourceIndex]
		row := &rows[index[v.r]]
		row.ObservedExit = s.exits.lookup(c.Chains, now)
		var recent volume
		if continuous {
			d := connectionDelta(s.previous, id, v, s.last, now)
			recent = volume{d.up, d.down}
			*row.Recent = row.Recent.plus(recent)
		}
		for j, name := range row.Hops {
			if slices.Contains(row.Hops[:j], name) {
				continue
			}
			usage := s.links[name]
			usage.Name = name
			usage.Active++
			usage.Recent = usage.Recent.plus(recent)
			usage.Observed = usage.Observed.plus(recent)
			s.links[name] = usage
		}
		a.Total.Active++
		// Inner dialer connections may carry the same payload as their
		// parent. The core's global counters account for this and short flows.
		if meter == nil && !strings.EqualFold(c.Metadata.Inbound, "INNER") {
			a.Total.Recent = a.Total.Recent.plus(recent)
		}
		key := sha256.Sum256([]byte(c.ID))
		destination := liveDestination(c)
		a.Connections = append(a.Connections, connectionDetail{
			ID: hex.EncodeToString(key[:12]), RouteID: row.ID, Destination: destination,
			ResolvedDestination: liveResolvedDestination(c, destination),
			Network:             strings.ToUpper(shortText(c.Metadata.Network, 12)), Process: connectionProcess(c), Application: bundleName(c.Metadata.ProcessPath),
			Rule: shortText(c.Rule, 64), RuleGroup: ruleGroup(c.Rule, c.RulePayload), Inbound: shortText(c.Metadata.Inbound, 32),
			Bytes: volume{v.up, v.down}, Recent: recent,
		})
	}
	if continuous && meter != nil {
		a.Total.Recent = volume{meter.Up - s.core.Up, meter.Down - s.core.Down}
	}
	s.total = s.total.plus(a.Total.Recent)
	a.Total.Observed = s.total
	a.Links = make([]linkUsage, 0, len(s.links))
	for _, usage := range s.links {
		a.Links = append(a.Links, usage)
	}
	slices.SortFunc(a.Links, func(x, y linkUsage) int { return strings.Compare(x.Name, y.Name) })
	s.previous, s.last, s.core = current, now, meter
	return a
}

// Only named geographic categories and rule sets belong on the map.
// Other rule payloads may contain process paths, expressions or URLs.
func ruleGroup(rule, payload string) string {
	switch strings.ToUpper(strings.ReplaceAll(rule, "-", "")) {
	case "GEOSITE", "GEOIP", "RULESET":
	default:
		return ""
	}
	if len(payload) > 96 || strings.IndexFunc(payload, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-._@", r)
	}) >= 0 {
		return ""
	}
	return payload
}

func shortText(value string, limit int) string {
	if len(value) > limit || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return ""
	}
	return value
}

// Multiple helper executables inside one macOS app belong together. The
// outer bundle basename is the only part of the path exposed to the UI.
func bundleName(path string) string {
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	before, _, ok := strings.Cut(path, ".app/Contents/")
	if !ok || strings.HasSuffix(before, "/") {
		return ""
	}
	return processName(before)
}

func processName(value string) string {
	if value == "" {
		return ""
	}
	return shortText(filepath.Base(strings.ReplaceAll(value, "\\", "/")), 128)
}

func connectionProcess(c *mihomo.TrafficConnection) string {
	if process := processName(c.Metadata.Process); process != "" {
		return process
	}
	if strings.HasPrefix(c.Metadata.ProcessPath, "/") {
		return processName(c.Metadata.ProcessPath)
	}
	return ""
}

func liveDestination(c *mihomo.TrafficConnection) string {
	host := shortText(c.Metadata.Host, 253)
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		host = ip.String()
	} else if strings.IndexFunc(host, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '-' && r != '_'
	}) >= 0 {
		host = ""
	}
	if host == "" {
		ip, err := netip.ParseAddr(c.Metadata.Destination)
		if err != nil || ip.IsUnspecified() {
			return ""
		}
		host = ip.String()
	}
	if c.Metadata.Port != 0 {
		return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(int(c.Metadata.Port)))
	}
	return host
}

func liveResolvedDestination(c *mihomo.TrafficConnection, displayed string) string {
	ip, err := netip.ParseAddr(c.Metadata.Destination)
	if err != nil || ip.IsUnspecified() {
		return ""
	}
	resolved := ip.String()
	if c.Metadata.Port != 0 {
		resolved = net.JoinHostPort(resolved, strconv.Itoa(int(c.Metadata.Port)))
	}
	if resolved == displayed {
		return ""
	}
	return resolved
}

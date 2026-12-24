// Package scoreboard presents recorded evidence. It never selects a proxy.
package scoreboard

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/stability"
)

type Input struct {
	Stability   []history.StabilityEvent
	Config      config.Config
	From, Until time.Time
	Inventory   map[string]model.Proxy
	History     history.ScoreHistory
	Snapshot    history.Snapshot
	Decisions   []history.Decision
}

type Board struct {
	Unattributed    *Stability `json:"unattributed,omitempty"`
	AppWatch        bool       `json:"appWatch"`
	IdleSeconds     int        `json:"idleSeconds"`
	TargetCount     int        `json:"targetCount"`
	IntervalSeconds int        `json:"intervalSeconds"`
	From            time.Time  `json:"from"`
	Until           time.Time  `json:"until"`
	Groups          []Group    `json:"groups"`
	Warnings        []string   `json:"warnings,omitempty"`
}

type Group struct {
	Scheduled   bool              `json:"scheduled"`
	Rounds      []stability.Round `json:"rounds,omitempty"`
	Name        string            `json:"name"`
	Path        string            `json:"path"` // direct, front, final
	Chain       string            `json:"chain"`
	Target      string            `json:"target"`
	Current     string            `json:"current"`
	Live        bool              `json:"live"`
	CanSurvey   bool              `json:"canSurvey"`
	RecentIPs   int               `json:"recentIPs"`
	MatchingIPs int               `json:"matchingIPs"`
	Switches    int               `json:"switches"`
	Same        int               `json:"same"`
	Changed     int               `json:"changed"`
	Unverified  int               `json:"unverified"`
	Drifts      int               `json:"drifts"`
	Transitions []Transition      `json:"transitions,omitempty"`
	Nodes       []Row             `json:"nodes"`
	Addresses   []Row             `json:"addresses"`
}

// Bin keeps unknown checks separate from actual disagreement. Windows roll
// back from the observation cutoff in hours (24h) or whole days.
type Bin struct {
	Hit     int `json:"hit"`
	Miss    int `json:"miss"`
	Unknown int `json:"unknown"`
}

type Row struct {
	Review        *stability.Review    `json:"review,omitempty"`
	Stability     *Stability           `json:"stability,omitempty"`
	ProbeOnly     bool                 `json:"probeOnly,omitempty"`
	LastTrace     *history.ScoreEvent  `json:"lastTrace,omitempty"`
	Countries     map[string]int       `json:"countries,omitempty"`
	Bins          []Bin                `json:"bins,omitempty"`
	Name          string               `json:"name"`
	Present       bool                 `json:"present"`
	Status        string               `json:"status"`
	Matched       int                  `json:"matched"`
	Mismatched    int                  `json:"mismatched"`
	Unknown       int                  `json:"unknown"`
	Unpaired      int                  `json:"unpaired"`
	Compared      int                  `json:"compared"`
	Different     int                  `json:"different"`
	Changes       int                  `json:"changes"`
	CFChanges     int                  `json:"cfChanges"`
	Streak        int                  `json:"streak"`
	Days          int                  `json:"days"`
	FirstAt       *time.Time           `json:"firstAt,omitempty"`
	Since         *time.Time           `json:"since,omitempty"`
	LastMismatch  *time.Time           `json:"lastMismatch,omitempty"`
	LastChange    *history.ScoreEvent  `json:"lastChange,omitempty"`
	Latest        *history.ScoreEvent  `json:"latest,omitempty"`
	Evidence      []history.ScoreEvent `json:"evidence,omitempty"`
	Related       []string             `json:"related"`
	Pulses        int64                `json:"pulses"`
	PulseFailures int64                `json:"pulseFailures"`
	PulseMS       int64                `json:"pulseMs"`
	Sweeps        int                  `json:"sweeps"`
	SweepFailures int                  `json:"sweepFailures"`
	Mbps          float64              `json:"mbps"`
	DelayMS       float64              `json:"delayMs"`
}

type metrics struct {
	Row
	readings []history.ScoreEvent
	samples  []float64
	delays   []float64
}

func validName(name string) bool {
	clean := strings.TrimSpace(strings.TrimPrefix(name, "chain:"))
	return clean != "" && len(name) <= 256 && !strings.Contains(clean, "://") && !strings.HasPrefix(clean, "/") && !strings.HasPrefix(clean, "~/") &&
		!strings.ContainsAny(name, "\u2028\u2029") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func Build(in Input) Board {
	b := Board{From: in.From, Until: in.Until, Groups: []Group{}}
	b.AppWatch = in.Config.AppWatch.Enabled
	b.IdleSeconds = int(in.Config.LongConnection.Idle.Seconds())
	b.TargetCount = len(in.Config.LongConnection.Targets)
	b.IntervalSeconds = int(in.Config.LongConnection.Interval.Seconds())
	for _, e := range in.Stability {
		if e.Kind == history.StabilityApp && e.Group == "" && !e.At.Before(in.From) && e.At.Before(in.Until) {
			observeStability(&b.Unattributed, e)
		}
	}
	// Direct selectors first. A front's physical evidence and a production
	// tunnel's final evidence are never pooled, even for identical node names.
	for _, path := range []string{"direct", "front", "final"} {
		for _, c := range in.Config.Groups {
			if (path == "direct") != (c.Chain == "") || !validName(c.Name) || c.Chain != "" && !validName(c.Chain) {
				continue
			}
			b.Groups = append(b.Groups, buildGroup(in, c, path))
		}
	}
	return b
}

func buildGroup(in Input, c config.Group, path string) Group {
	g := Group{Name: c.Name, Target: c.GoogleCountry, Path: path, Nodes: []Row{}, Addresses: []Row{}}
	if path == "final" {
		g.Chain = c.Chain
	}
	live, ok := in.Inventory[c.Name]
	g.Live = ok && live.Type == "Selector" && live.All != nil
	if g.Live && validName(live.Now) {
		g.Current = live.Now
	}
	g.CanSurvey = g.Live && path == "direct" && c.GoogleCountry != "" && in.Config.Speed.TraceURL != ""
	nodes, ips := map[string]*metrics{}, map[string]*metrics{}
	get := func(name string) *metrics {
		if nodes[name] == nil {
			nodes[name] = &metrics{Row: Row{Name: name}}
		}
		return nodes[name]
	}
	if g.Live {
		for _, name := range live.All {
			member := in.Inventory[name]
			if validName(name) && name != in.Config.Mihomo.TestGroup && member.Name == name && member.Type != "" && member.Physical() && member.Dialer == "" {
				get(name).Present = true
			}
		}
	} else if n := in.Snapshot.Selections[c.Name].Node; validName(n) {
		get(n)
	}

	type identity struct {
		node string
		ns   int64
	}
	seen := map[identity]bool{}
	within := func(at time.Time) bool { return !at.Before(in.From) && at.Before(in.Until) }
	var active []history.ScoreEvent
	add := func(e history.ScoreEvent) {
		if e.IP != "" && e.TraceAt == nil && e.Source != history.ScoreSnapshot {
			at := e.At
			e.TraceAt = &at
		}
		key := identity{e.Node, e.At.UnixNano()}
		if !within(e.At) || seen[key] || !validName(e.Node) {
			return
		}
		seen[key] = true
		row := get(e.Node)
		row.readings = append(row.readings, e)
		if e.IP != "" {
			if ips[e.IP] == nil {
				ips[e.IP] = &metrics{Row: Row{Name: e.IP}}
			}
			ip := ips[e.IP]
			ip.readings = append(ip.readings, e)
		}
		if e.Source == history.ScoreCurrent {
			active = append(active, e)
		}
	}
	var changes []history.ScoreEvent
	profile := in.Config.DownloadProfile(1, in.Config.Speed.SweepBytes)
	sweeps := map[identity]bool{}
	addSweep := func(e history.ScoreEvent) {
		row := nodes[e.Node]
		key := identity{e.Node, e.At.UnixNano()}
		if row == nil || sweeps[key] || !within(e.At) || path == "final" || e.Target != profile.Target || e.Bytes != profile.TotalBytes {
			return
		}
		if provider := in.Inventory[e.Node].Provider; provider != "" && provider != e.Provider {
			return
		}
		sweeps[key] = true
		row.Sweeps++
		if e.Mbps > 0 {
			row.samples = append(row.samples, e.Mbps)
		} else {
			row.SweepFailures++
		}
		if e.DelayMS > 0 {
			row.delays = append(row.delays, float64(e.DelayMS))
		}
	}

	for _, e := range in.History.Events {
		if e.Group != c.Name || !within(e.At) || !validName(e.Node) {
			continue
		}
		switch e.Kind {
		case history.ScoreExit:
			if e.Chain == g.Chain {
				add(e)
			}
		case history.ScoreSwitch:
			if validName(e.Before) {
				changes = append(changes, e)
			}
		case history.ScoreSweep:
			if path != "final" {
				get(e.Node)
				addSweep(e)
			}
		}
	}
	// Older decisions retain the country but not the public address. A matching
	// timestamp deduplicates the same proof across the journal and decision.
	for _, d := range in.Decisions {
		if d.Group != c.Name || d.Chain != c.Chain || path == "final" {
			continue
		}
		fromDecision := func(node string, v *history.GoogleRegionObservation) {
			if v == nil {
				return
			}
			add(history.ScoreEvent{Kind: history.ScoreExit, At: v.At, Group: d.Group, Node: node, Source: history.ScoreDecision, Google: v.Country, Reason: v.Reason})
		}
		fromDecision(d.Before, d.CurrentGoogle)
		for _, v := range d.Candidates {
			fromDecision(v.Node, v.Google)
		}
	}
	for _, p := range in.History.Pulses {
		if p.Group != c.Name || p.Chain != g.Chain || !validName(p.Node) {
			continue
		}
		row := get(p.Node)
		row.Pulses += p.Attempts
		row.PulseFailures += p.Failures
		row.PulseMS += p.TotalMS
	}
	for _, s := range in.Snapshot.Samples {
		if s.Scope != "front" || s.Kind != "sweep" || s.Profile != profile {
			continue
		}
		e := history.ScoreEvent{At: s.At, Node: s.Node, Provider: s.Provider, Bytes: s.Profile.TotalBytes, Target: s.Profile.Target}
		if s.Error == "" && s.Failures == 0 {
			e.Mbps = s.Mbps
		}
		if ms, valid := s.ProbeLatency(); valid {
			e.DelayMS = ms
		}
		addSweep(e)
	}

	if path != "final" {
		g.Scheduled = in.Config.LongConnection.Scheduled(c.Name)
		var probes []history.StabilityEvent
		for _, e := range in.Stability {
			if e.Group != c.Name || !e.At.Before(in.Until) || !validName(e.Node) {
				continue
			}
			if e.Kind != history.StabilityApp {
				probes = append(probes, e)
			}
			if !within(e.At) {
				continue
			}
			row := get(e.Node)
			observeStability(&row.Stability, e)
			row.Stability.observeTarget(e)
			// Never assign a standalone application event to a country or an
			// unobserved IP by using the selector's current choice.
			if ip := ips[e.IP]; ip != nil && e.TraceAt != nil {
				observeStability(&ip.Stability, e)
			}
		}
		// Raw counts respect the selected window. Recovery and the two most
		// recent rounds must not change when the user changes that window.
		analysis := stability.Analyze(c.Name, in.Config.LongConnection, probes)
		g.Rounds = analysis.Recent
		for _, round := range g.Rounds {
			for _, e := range round.Readings {
				get(e.Node)
			}
		}
		for name, row := range nodes {
			row.Review = analysis.Nodes[name]
		}
	}
	for _, n := range nodes {
		n.ProbeOnly = path != "final" && c.Excluded(n.Name)
		n.finish(in.From, in.Until, g.Target, false)
		if n.LastTrace != nil && n.Present && in.Until.Sub(*n.LastTrace.TraceAt) <= 24*time.Hour {
			ips[n.LastTrace.IP].Present = true
		}
		g.Nodes = append(g.Nodes, n.Row)
	}
	for _, ip := range ips {
		ip.finish(in.From, in.Until, g.Target, true)
		if ip.Present {
			g.RecentIPs++
			if ip.Status == "matched" {
				g.MatchingIPs++
			}
		}
		g.Addresses = append(g.Addresses, ip.Row)
	}
	slices.SortFunc(g.Nodes, order)
	slices.SortFunc(g.Addresses, order)
	g.compareChanges(in, active, changes)
	return g
}

func order(a, b Row) int {
	if a.Present != b.Present {
		if a.Present {
			return -1
		}
		return 1
	}
	tier := func(r Row) int {
		switch r.Status {
		case "matched":
			if r.Mismatched > 0 {
				return 1
			}
			return 0
		case "mismatch":
			return 2
		case "unknown", "stale":
			return 3
		default:
			return 4
		}
	}
	if x := cmp.Compare(tier(a), tier(b)); x != 0 {
		return x
	}
	if x := cmp.Compare(b.Days, a.Days); x != 0 {
		return x
	}
	if x := cmp.Compare(b.Mbps, a.Mbps); x != 0 {
		return x
	}
	return cmp.Compare(a.Name, b.Name)
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return (v[len(v)/2] + v[(len(v)-1)/2]) / 2
}

func (m *metrics) finish(from, until time.Time, target string, byIP bool) {
	width := 24 * time.Hour
	if until.Sub(from) <= 24*time.Hour {
		width = time.Hour
	}
	if target != "" && len(m.readings) > 0 {
		m.Bins = make([]Bin, (until.Sub(from)+width-1)/width)
	}
	m.Countries = map[string]int{}
	m.Mbps = median(m.samples)
	m.DelayMS = median(m.delays)
	related, days := map[string]bool{}, map[string]bool{}
	slices.SortStableFunc(m.readings, func(a, b history.ScoreEvent) int { return a.At.Compare(b.At) })
	lastGoogle, lastCF := "", ""
	for i := range m.readings {
		e := &m.readings[i]
		if e.IP != "" && e.TraceAt != nil && (m.LastTrace == nil || e.TraceAt.After(*m.LastTrace.TraceAt)) {
			m.LastTrace = e
		}
		if len(m.Bins) > 0 {
			b := &m.Bins[e.At.Sub(from)/width]
			switch {
			case e.Google == target:
				b.Hit++
			case e.Google != "":
				b.Miss++
			case e.Reason != "":
				b.Unknown++
			}
		}
		if i == 0 {
			m.FirstAt = &e.At
		}
		if byIP {
			related[e.Node] = true
		} else if e.IP != "" {
			related[e.IP] = true
		}
		if e.CF != "" {
			if lastCF != "" && e.CF != lastCF {
				m.CFChanges++
				m.LastChange = e
			}
			lastCF = e.CF
		}
		if e.Google == "" {
			if e.Reason != "" {
				m.Unknown++
			}
			// A Trace-only lookup never inherits a country from an older address.
			if e.Reason != "" || m.Latest == nil || m.Latest.IP != e.IP {
				m.Streak = 0
				m.Since = nil
				m.Latest = e
			}
			continue
		}
		m.Latest = e
		m.Countries[e.Google]++
		days[e.At.Local().Format(time.DateOnly)] = true
		if lastGoogle != "" && lastGoogle != e.Google {
			m.Changes++
			m.LastChange = e
		}
		lastGoogle = e.Google
		if e.IP == "" {
			m.Unpaired++
		}
		if e.CF != "" {
			m.Compared++
			if e.Google != e.CF {
				m.Different++
			}
		}
		if target != "" {
			if e.Google == target {
				if m.Streak == 0 {
					m.Since = &e.At
				}
				m.Streak++
				m.Matched++
			} else {
				m.Mismatched++
				m.LastMismatch = &e.At
				m.Streak = 0
				m.Since = nil
			}
		}
	}
	m.Days = len(days)
	m.Related = slices.Sorted(maps.Keys(related))
	if m.Related == nil {
		m.Related = []string{}
	}
	m.Status = "missing"
	if v := m.Latest; v != nil {
		switch {
		case until.Sub(v.At) > 24*time.Hour:
			m.Status = "stale"
		case v.Google == "" || target == "":
			m.Status = "unknown"
		case v.Google == target:
			m.Status = "matched"
		default:
			m.Status = "mismatch"
		}
	}
	for i := len(m.readings) - 1; i >= 0 && len(m.Evidence) < 12; i-- {
		m.Evidence = append(m.Evidence, m.readings[i])
	}
}

// Package appwatch extracts only error categories and timestamps from local
// Antigravity generation logs. No prompts or request identifiers leave Poll.
package appwatch

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxAge = 15 * time.Minute

type Route struct {
	Group, Node, Host, Process string
	StartedAt                  time.Time
}

type Incident struct {
	Start, End  time.Time
	Sequence    uint32
	Group, Node string
	Attempts    int
	Errors      map[string]int
}
type path struct{ group, node string }
type snapshot struct {
	at, since time.Time
	route     path
}
type generation struct {
	response, retryUntil, updated time.Time
	report                        Incident
}
type Collector struct {
	path               string
	started, available bool
	sequence           uint32
	earliest, last     time.Time
	file               os.FileInfo
	offset             int64
	anchor, partial    []byte
	discard            bool
	streams            map[string]generation
	snapshots          []snapshot
}

func New(name string) *Collector { return &Collector{path: name, streams: map[string]generation{}} }

// Available reports whether the last poll found a regular log file.
func (c *Collector) Available() bool { return c.available }

// Poll is called by one goroutine, with local wall time and a fresh connection
// snapshot. Skip pre-existing log bytes on startup and bound memory on bursts.
func (c *Collector) Poll(now time.Time, routes []Route) ([]Incident, error) {
	first := !c.started
	if first {
		c.earliest = now.Truncate(time.Second)
		c.started = true
	}
	c.observe(now, routes)
	for id, g := range c.streams {
		if now.Sub(g.updated) > maxAge {
			delete(c.streams, id)
		}
	}
	c.available = false
	info, err := os.Lstat(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular application log")
	}
	f, err := os.Open(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, errors.New("log changed while opening")
	}
	c.available = true
	if first {
		c.file = opened
		c.offset = opened.Size()
		if err := c.anchorAt(f); err != nil {
			return nil, err
		}
		c.discard = len(c.anchor) > 0 && c.anchor[len(c.anchor)-1] != '\n'
		return nil, nil
	}
	if c.file != nil && (!os.SameFile(c.file, opened) || opened.Size() < c.offset || !c.matches(f)) {
		c.offset, c.anchor, c.partial, c.discard = 0, nil, nil, false
		c.earliest = now.Add(-30 * time.Second)
		if !c.last.Before(c.earliest) {
			c.earliest = c.last.Add(time.Nanosecond)
		}
		clear(c.streams)
	}
	c.file = opened
	if opened.Size() <= c.offset {
		return nil, nil
	}
	p := make([]byte, min(int64(128<<10), opened.Size()-c.offset))
	n, err := f.ReadAt(p, c.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	c.offset += int64(n)
	if err := c.anchorAt(f); err != nil {
		return nil, err
	}
	return c.consume(now, p[:n]), nil
}

func (c *Collector) anchorAt(f *os.File) error {
	k := min(c.offset, 32)
	c.anchor = make([]byte, k)
	if k == 0 {
		return nil
	}
	_, err := f.ReadAt(c.anchor, c.offset-k)
	return err
}

func (c *Collector) matches(f *os.File) bool {
	if len(c.anchor) == 0 {
		return true
	}
	var b [32]byte
	p := b[:len(c.anchor)]
	_, err := f.ReadAt(p, c.offset-int64(len(p)))
	return err == nil && bytes.Equal(p, c.anchor)
}

func (c *Collector) consume(now time.Time, p []byte) []Incident {
	var out []Incident
	for len(p) > 0 {
		line, rest, complete := bytes.Cut(p, []byte{'\n'})
		if !c.discard && len(c.partial)+len(line) <= 16<<10 {
			c.partial = append(c.partial, line...)
			if complete {
				if event, ok := c.parse(now, string(c.partial)); ok {
					out = append(out, event)
				}
			}
		} else {
			c.discard = true
			c.partial = nil
		}
		if !complete {
			break
		}
		c.partial, c.discard, p = c.partial[:0], false, rest
	}
	return out
}

var header = regexp.MustCompile(`^(?:ERROR: logging before google\.Init: )?[IWEF]([0-9]{4}) +([0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?) +([0-9]{1,20}) +([[:alnum:]_]+\.go):[0-9]+\] +(.*)$`)
var retryDelay = regexp.MustCompile(`retrying in ([0-9a-z.µ]+)`)

func lineTime(now time.Time, day, clock string) time.Time {
	for _, year := range []int{0, -1, 1} {
		stamp := now.AddDate(year, 0, 0).Format("2006") + " " + day + " " + clock
		at, err := time.ParseInLocation("2006 0102 15:04:05", stamp, now.Location())
		if err == nil && !at.After(now.Add(2*time.Second)) && at.After(now.Add(-maxAge)) {
			return at
		}
	}
	return time.Time{}
}

func category(s string) string {
	s = strings.ToLower(s)
	switch {
	case strings.Contains(s, "bad record mac"), strings.Contains(s, "record layer failure"):
		return "tls_record"
	case strings.Contains(s, "connection reset"), strings.Contains(s, "broken pipe"):
		return "reset"
	case strings.Contains(s, "timeout"), strings.Contains(s, "timed out"), strings.Contains(s, "deadline exceeded"):
		return "timeout"
	case strings.Contains(s, "unexpected eof"), strings.HasSuffix(s, ": eof"), strings.Contains(s, ": eof,"):
		return "eof"
	}
	return ""
}

func (c *Collector) parse(now time.Time, line string) (Incident, bool) {
	fields := header.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
	if fields == nil {
		return Incident{}, false
	}
	at := lineTime(now, fields[1], fields[2])
	if at.Before(c.earliest) {
		return Incident{}, false
	}
	if at.After(c.last) {
		c.last = at
	}
	id, src, msg := fields[3], fields[4], fields[5]
	g, exists := c.streams[id]
	if src == "http_helpers.go" && strings.Contains(msg, ":streamGenerateContent") && strings.Contains(msg, "ResponseID:") {
		if !exists && len(c.streams) >= 512 {
			return Incident{}, false
		}
		if !g.retryUntil.After(at) || !g.response.IsZero() {
			c.sequence++
			g = generation{report: Incident{Start: at, Sequence: c.sequence}}
		}
		g.response, g.updated = at, at
		c.streams[id] = g
		return Incident{}, false
	}
	retry := src == "machine_generate.go" && strings.HasPrefix(msg, "Run: attempt ") && strings.Contains(msg, " failed")
	terminal := src == "errorreport.go" && strings.Contains(msg, "stream reading error:")
	if !exists || g.response.IsZero() || at.Before(g.response) || !retry && !terminal {
		return Incident{}, false
	}
	k := category(msg)
	delete(c.streams, id)
	if k == "" {
		return Incident{}, false
	}
	p := c.pathDuring(g.response, at)
	r := &g.report
	if r.Attempts == 0 {
		r.Group, r.Node = p.group, p.node
		r.Errors = map[string]int{}
	} else if r.Group != p.group || r.Node != p.node {
		// A cross-node retry is one unattributed incident, not one fault per node.
		r.Group, r.Node = "", ""
	}
	r.End = at
	r.Attempts++
	r.Errors[k]++
	if delay := retryDelay.FindStringSubmatch(msg); retry && len(delay) == 2 {
		if wait, err := time.ParseDuration(delay[1]); err == nil && wait >= 0 && wait <= maxAge-time.Minute {
			g.retryUntil = at.Add(wait + time.Minute)
			g.updated, g.response = at, time.Time{}
			c.streams[id] = g
		}
	}
	out := *r
	out.Errors = maps.Clone(r.Errors)
	return out, true
}

func (r Route) Matches() bool {
	h := strings.TrimRight(strings.ToLower(r.Host), ".")
	return filepath.Base(r.Process) == "language_server" && (h == "daily-cloudcode-pa.googleapis.com" || h == "cloudcode-pa.googleapis.com")
}

func (c *Collector) observe(now time.Time, routes []Route) {
	snap := snapshot{at: now}
	for _, r := range routes {
		if !r.Matches() {
			continue
		}
		p := path{r.Group, r.Node}
		if r.Group == "" || r.Node == "" || r.StartedAt.IsZero() || r.StartedAt.After(now) || snap.route != (path{}) && snap.route != p {
			snap.route = path{}
			break
		}
		snap.route = p
		if snap.since.IsZero() || r.StartedAt.Before(snap.since) {
			snap.since = r.StartedAt
		}
	}
	for len(c.snapshots) > 0 && (now.Sub(c.snapshots[0].at) > maxAge || len(c.snapshots) >= 2048) {
		c.snapshots = c.snapshots[1:]
	}
	c.snapshots = append(c.snapshots, snap)
}

func (c *Collector) pathDuring(start, end time.Time) path {
	var common path
	if len(c.snapshots) == 0 || c.snapshots[0].at.After(start) {
		return common
	}
	last := start
	for _, p := range c.snapshots {
		if p.at.Before(start) || p.at.After(end) {
			continue
		}
		if p.at.Sub(last) > 12*time.Second || p.since.After(start) || p.route == (path{}) || common != (path{}) && p.route != common {
			return path{}
		}
		common, last = p.route, p.at
	}
	if end.Sub(last) > 12*time.Second {
		return path{}
	}
	return common
}

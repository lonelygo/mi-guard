// Package guard measures candidates through a dedicated selector in the running core.
package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

type Runner struct {
	Cfg    config.Config
	Core   *mihomo.Client
	Store  *history.Store
	Notify func(kind, title, body string)
	// NotifyEvent links a switch notification to its durable decision record.
	// Notify remains the compatibility path for summaries and older callers.
	NotifyEvent    func(kind, title, body, eventID string)
	TryNotifyEvent func(kind, title, body, eventID string, onFailure func() error) bool
	Log            *slog.Logger

	geoCheck     func(context.Context, config.Group, []string) (probe.GeoResult, error)
	exitCheck    func(context.Context, string, string, time.Duration, probe.RouteCheck) (probe.ExitResult, error)
	countryCheck countryLookup
	// A 429 pauses further automatic lookups across this daemon's groups.
	countryResume atomic.Int64
}

// A core can be shared by guard configs with different history files. Use a
// per-user resource lock for its mutable selectors, independently of accounting.
func withSelectorLock(ctx context.Context, name string, fn func() error) error {
	base := filepath.Join(os.TempDir(), fmt.Sprintf("mi-guard-%d", os.Getuid()), "selectors")
	return history.New(base, 1, 1).WithLock(ctx, name, fn)
}

func (r *Runner) Managed(name string) (config.Group, bool) {
	for _, g := range r.Cfg.Groups {
		if g.Name == name {
			return g, true
		}
	}
	return config.Group{}, false
}

func physical(p model.Proxy) bool { return p.Physical() }

// Candidates returns controller names after provider overrides. Only direct
// physical members can be applied to a managed production selector.
func (r *Runner) Candidates(ctx context.Context, group string) ([]string, error) {
	return r.candidates(ctx, group, false, false, false)
}

// ProbeCandidates includes observation-only leaves, even when every node is
// excluded from automatic selection. It does not relax isolation or membership.
func (r *Runner) ProbeCandidates(ctx context.Context, group string) ([]string, error) {
	return r.candidates(ctx, group, false, false, true)
}

// BenchCandidates expands unmanaged groups for read-only scans. Only direct
// members may influence a manual selector's --apply ranking.
func (r *Runner) BenchCandidates(ctx context.Context, target BenchTarget, apply bool) ([]string, error) {
	return r.candidates(ctx, target.Group.Name, true, apply, !apply || target.Type == "Selector")
}

func (r *Runner) candidates(ctx context.Context, group string, benchScan, apply, probeOnly bool) ([]string, error) {
	all, err := r.Core.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	g, managed := r.Managed(group)
	target, ok := all[group]
	if !ok {
		return nil, fmt.Errorf("unknown proxy group %s", model.QuoteName(group))
	}
	if target.All == nil {
		return nil, fmt.Errorf("proxy %s has no candidates", model.QuoteName(group))
	}
	if !benchScan && managed && target.Type != "Selector" {
		return nil, fmt.Errorf("%s is %s, want Selector", model.QuoteName(group), target.Type)
	}
	benchName := r.Cfg.Mihomo.TestGroup
	bench, ok := all[benchName]
	if !ok || bench.Type != "Selector" {
		return nil, fmt.Errorf("load the dedicated Mihomo selector %s first", model.QuoteName(benchName))
	}
	if err := validateBenchIsolation(all, benchName); err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(bench.All))
	for _, name := range bench.All {
		allowed[name] = true
	}
	var exclude *regexp.Regexp
	if !probeOnly && managed && g.Exclude != "" {
		exclude = regexp.MustCompile(g.Exclude)
	}
	// GLOBAL can list the dedicated selector even when no production route
	// uses it. Its private member list is not part of a production scan.
	seen := map[string]bool{group: true, benchName: true}
	directOnly := target.Type == "Selector" && (managed || apply)
	var names []string
	var visit func(string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		p, ok := all[name]
		if !ok {
			return
		}
		if physical(p) {
			if allowed[name] && (!managed || p.Dialer == "") && (exclude == nil || !exclude.MatchString(name)) {
				names = append(names, name)
			}
		} else if !directOnly {
			for _, member := range p.All {
				visit(member)
			}
		}
	}
	var nested []string
	for _, member := range target.All {
		if directOnly && all[member].All != nil {
			nested = append(nested, member)
			continue
		}
		visit(member)
	}
	if len(names) == 0 && benchScan && apply {
		// A group containing only other groups can still be benchmarked. The
		// apply step reports that its measured leaves aren't direct choices.
		directOnly = false
		for _, member := range nested {
			visit(member)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no eligible physical members of %s in %s", model.QuoteName(group), model.QuoteName(benchName))
	}
	return names, nil
}

// DownloadBatch verifies each tunnel concurrently before reading the payload.
// Keep one peer per stream. A partial set cannot explain the aggregate speed.
type downloadPeers struct {
	mu  sync.Mutex
	ips []string
}

func (p *downloadPeers) add(ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ips = append(p.ips, ip)
}

func (p *downloadPeers) complete(streams int) (out [model.MaxDownloadStreams]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ips) == streams && streams <= len(out) && !slices.Contains(p.ips, "") {
		slices.Sort(p.ips)
		copy(out[:], p.ips)
	}
	return out
}

func (r *Runner) Measure(ctx context.Context, node, kind string, limit int64) (s model.Sample, err error) {
	streams := 1
	if kind == "bench" {
		streams = r.Cfg.Speed.BenchStreams
	}
	err = withSelectorLock(ctx, "measure", func() (err error) {
		p, err := r.Core.Proxy(ctx, node)
		if err != nil {
			return err
		}
		if !physical(p) {
			return fmt.Errorf("%s is not a physical proxy", model.QuoteName(node))
		}
		group := r.Cfg.Mihomo.TestGroup
		before, err := r.Core.Proxy(ctx, group)
		if err != nil {
			return err
		}
		if before.Type != "Selector" || !slices.Contains(before.All, node) {
			return fmt.Errorf("%s is not an available member of test selector %s", model.QuoteName(node), model.QuoteName(group))
		}
		// A measurement without a full grant must leave the live selector alone.
		res, err := r.Store.Reserve(ctx, limit, r.Cfg.Speed.ReservationLimit())
		if err != nil {
			return err
		}
		attributed := false
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if attributed {
				err = errors.Join(err, r.Store.Finish(closeCtx, res, s))
			} else {
				err = errors.Join(err, r.Store.Discard(closeCtx, res, s.Bytes))
				s = model.Sample{}
			}
		}()
		if res.Bytes < limit {
			return fmt.Errorf("%w: need %d bytes, %d available", history.ErrBudget, limit, res.Bytes)
		}
		if before.Now != node {
			defer func() {
				restore, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				current, e := r.Core.Proxy(restore, group)
				if e == nil && current.Now == node {
					e = r.Core.Select(restore, group, before.Now)
				}
				if e != nil {
					err = errors.Join(err, fmt.Errorf("restore test selector: %w", e))
				}
			}()
			if err = r.Core.Select(ctx, group, node); err != nil {
				return err
			}
		}
		selected, err := r.Core.Proxy(ctx, group)
		if err != nil {
			return err
		}
		if selected.Now != node {
			return errors.New("test selector changed before measurement")
		}
		s = model.Sample{At: time.Now().UTC(), Scope: "front", Kind: kind, Node: node, ProxyType: p.Type, Provider: p.Provider, Attempts: 1, Profile: r.Cfg.DownloadProfile(streams, limit)}
		if p.Dialer != "" {
			s.Scope = "chain:" + node
		}
		s.LatencyMS, err = r.Core.Delay(ctx, node, r.Cfg.Speed.LivenessURL, r.Cfg.Schedule.HeartbeatTimeout)
		if err != nil {
			status, unavailable := mihomo.ProbeStatus(err)
			if !unavailable {
				return err
			}
			s.Failures = 1
			s.Error = fmt.Sprintf("204 probe: HTTP %d", status)
			attributed = true
			return nil
		}
		s.Attempts++
		var peers downloadPeers
		check := func(ctx context.Context, conn net.Conn) error {
			proof, err := r.Core.VerifiedTunnel(ctx, conn, false, group, node)
			if err == nil {
				peers.add(proof.EntryIP)
			}
			return err
		}
		d, downloadErr := probe.DownloadBatch(ctx, r.Cfg.Mihomo.TestProxy, r.Cfg.Speed.URL, res.Bytes, r.Cfg.Speed.Timeout, streams, check)
		s.Bytes, s.ElapsedMS, s.Mbps = d.Bytes, d.ElapsedMS, d.Mbps
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(downloadErr, probe.ErrRoute) {
			return downloadErr
		}
		if downloadErr != nil {
			s.Failures++
			s.Error = downloadErr.Error()
			s.Mbps = 0
		}
		selected, err = r.Core.Proxy(ctx, group)
		if err != nil || selected.Now != node {
			s.Mbps = 0
			s.Error = "could not verify test selector after download"
			return errors.Join(errors.New(s.Error), err)
		}
		if downloadErr == nil && s.Scope == "front" && s.Mbps > 0 {
			s.EntryIPs = peers.complete(streams)
		}
		attributed = true
		return nil
	})
	// The quota ledger is authoritative. Optional metadata is written only
	// after settlement and outside the test selector lock.
	if err == nil && s.EntryIPs[0] != "" {
		save, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if e := r.Store.RecordDownloadEntries(save, s); e != nil {
			r.logWarn("record download peers failed", "error", e)
		}
	}
	return s, err
}

func (r *Runner) Scan(ctx context.Context, nodes []string, kind string, limit int64) ([]model.Sample, error) {
	return r.ScanWithProgress(ctx, nodes, kind, limit, nil)
}

// ScanProgress is emitted before each measurement and after its result is settled.
// A nil result identifies the node about to be measured.
type ScanProgress struct {
	Node             string
	Completed, Total int
	Result           *model.Sample
}

func (r *Runner) ScanWithProgress(ctx context.Context, nodes []string, kind string, limit int64, report func(ScanProgress)) ([]model.Sample, error) {
	unique := make([]string, 0, len(nodes))
	seen := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if !seen[n] {
			seen[n] = true
			unique = append(unique, n)
		}
	}
	out := make([]model.Sample, 0, len(unique))
	for i, n := range unique {
		if report != nil {
			report(ScanProgress{Node: n, Completed: i, Total: len(unique)})
		}
		s, err := r.Measure(ctx, n, kind, limit)
		if s.Node != "" {
			out = append(out, s)
			if report != nil {
				report(ScanProgress{Node: n, Completed: i + 1, Total: len(unique), Result: &s})
			}
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// checkGeo validates the selected exit using the configured live route.
func (r *Runner) checkGeo(ctx context.Context, g config.Group) (probe.GeoResult, error) {
	expectedRoute := []string{g.ProbeTarget()}
	if r.geoCheck != nil {
		return r.geoCheck(ctx, g, append([]string(nil), expectedRoute...))
	}
	return probe.GeoChecked(ctx, g.GeoProxy, r.Cfg.Speed.GeoURL, r.Cfg.Speed.TraceURL, g.ExpectedGeo, r.Cfg.Speed.Timeout, r.route(expectedRoute...))
}

// checkGeoObservation reuses the Geo request while independently proving the
// more specific route identity required for optional exit persistence. A
// failed exact proof does not turn a successful Geo health check into a
// recovery signal.
func (r *Runner) checkGeoObservation(ctx context.Context, g config.Group, exactRoute []string) (probe.GeoResult, error, bool) {
	if r.geoCheck != nil {
		result, err := r.geoCheck(ctx, g, append([]string(nil), exactRoute...))
		return result, err, err == nil
	}
	exactProven := true
	var tracePeer string
	check := func(ctx context.Context, connection net.Conn) error {
		proof, err := r.Core.VerifiedTunnel(ctx, connection, false, g.ProbeTarget())
		if err != nil {
			return err
		}
		// GeoChecked opens the domain request first, then a dedicated Trace
		// tunnel. Only the last verified peer belongs to its reported exit.
		tracePeer = proof.EntryIP
		for _, name := range exactRoute {
			if !slices.Contains(proof.Chains, name) {
				exactProven = false
			}
		}
		return nil
	}
	result, err := probe.GeoChecked(ctx, g.GeoProxy, r.Cfg.Speed.GeoURL, r.Cfg.Speed.TraceURL, g.ExpectedGeo, r.Cfg.Speed.Timeout, check)
	if exactProven && err == nil && result.IP != "" && g.Chain == "" {
		result.EntryIP = tracePeer
	}
	return result, err, exactProven
}

func (r *Runner) route(names ...string) probe.RouteCheck {
	return func(ctx context.Context, conn net.Conn) error { return r.Core.VerifyRoute(ctx, conn, names...) }
}

// CheckIngress opens a tunnel and inspects the live route without requesting a download.
func (r *Runner) CheckIngress(ctx context.Context, proxyURL, target string, names ...string) error {
	return probe.CheckRoute(ctx, proxyURL, target, r.Cfg.Speed.Timeout, r.route(names...))
}
func (r *Runner) ExitStatus(ctx context.Context, g config.Group) (probe.GeoResult, error) {
	return r.checkGeo(ctx, g)
}

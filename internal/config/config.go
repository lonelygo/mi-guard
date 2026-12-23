package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/share"
	"gopkg.in/yaml.v2"
)

var example = []byte(share.DefaultConfig())

func DefaultPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "mihomo-guard", "mihomo-guard.yaml")
}

func WriteExample(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(example)
	return errors.Join(err, f.Close())
}

func Load(path string) (Config, error) {
	c, err := LoadGuard(path)
	if err == nil && c.Mihomo.Secret == "" {
		if live, readErr := ReadCoreFile(c.Mihomo.ConfigPath); readErr == nil {
			c.Mihomo.Secret = live.Secret
		}
	}
	return c, err
}

// LoadGuard reads the guard YAML, applies defaults and resolves paths relative
// to that file. Offline commands can use it without opening the core config.
func LoadGuard(path string) (Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(example, &c); err != nil {
		return c, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, fmt.Errorf("%w (create with mihomo-guard init -c %q)", err, path)
	}
	if err != nil {
		return c, err
	}
	if err = yaml.UnmarshalStrict(b, &c); err != nil {
		return c, fmt.Errorf("guard YAML: %w", err)
	}
	if old := c.Speed.LegacyStreams; old != nil {
		if *old < 1 || *old > model.MaxDownloadStreams {
			return c, fmt.Errorf("streams_per_node must be from 1 to %d", model.MaxDownloadStreams)
		}
		// Old init files wrote 1. Only carry forward an explicitly customized
		// concurrent setting when the new manual setting is absent.
		if *old > 1 {
			var explicit struct {
				Speed struct {
					BenchStreams *int `yaml:"bench_streams"`
				} `yaml:"speedtest"`
			}
			if err := yaml.Unmarshal(b, &explicit); err != nil {
				return c, err
			}
			if explicit.Speed.BenchStreams == nil {
				c.Speed.BenchStreams = *old
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return c, err
	}
	helperPath := &c.Notifications.Helper
	for _, p := range []*string{&c.Mihomo.ConfigPath, &c.Mihomo.StableBinary, &c.History.File, &c.AppWatch.LogPath, helperPath, &c.FlightMap.CountryDB} {
		if p == &c.FlightMap.CountryDB && *p == "" {
			continue
		}
		if p == helperPath && *p == AutoNotificationHelper {
			continue
		}
		if *p == "" {
			return c, errors.New("empty file path in guard configuration")
		}
		if strings.HasPrefix(*p, "~/") {
			*p = filepath.Join(home, (*p)[2:])
		}
		if !filepath.IsAbs(*p) {
			if p == &c.FlightMap.CountryDB {
				c.FlightMap.CoreRelativeCountryDB = filepath.Join(filepath.Dir(c.Mihomo.ConfigPath), *p)
			}
			*p = filepath.Join(filepath.Dir(path), *p)
		}
		*p, err = filepath.Abs(*p)
		if err != nil {
			return c, err
		}
	}
	if err := c.validate(); err != nil {
		return c, err
	}
	if err := c.configureCountries(); err != nil {
		return c, err
	}
	return c, c.validateManagedOptions()
}

// Only explicitly named selectors can be promoted. A typo must not silently
// leave a production group on the legacy, permissive geo path.
func (c *Config) configureCountries() error {
	targets := c.Selection.GoogleCountry
	if len(targets) == 0 {
		return nil
	}
	declared := make(map[string]bool)
	for i := range c.Groups {
		group := &c.Groups[i]
		declared[group.Name] = true
		group.GoogleCountry = targets[group.Name]
	}
	for _, group := range c.Groups {
		follower := c.Selection.LinkedSelector(group)
		country, protected := targets[follower]
		if !protected || declared[follower] {
			continue
		}
		if follower == "" || follower == c.Mihomo.TestGroup {
			return errors.New("invalid google_country selector")
		}
		for _, existing := range c.Groups {
			if existing.Chain == follower {
				return fmt.Errorf("google_country needs a select group, not chain %s", model.QuoteName(follower))
			}
		}
		c.Groups = append(c.Groups, Group{
			Name: follower, Mode: GroupModeSelector, GoogleCountry: country,
			Exclude: group.Exclude, MinMbps: group.MinMbps,
		})
		declared[follower] = true
	}
	for name, country := range targets {
		if strings.TrimSpace(name) == "" || !declared[name] || country != "US" && country != "SG" {
			return fmt.Errorf("selection.google_country needs an exact managed or linked selector name and US or SG, got %s = %q", model.QuoteName(name), country)
		}
	}
	return nil
}

// Validate cross-group references after resolving all managed selectors.
func (c Config) validateManagedOptions() error {
	if c.Selection.IPAffinityMaxAge < time.Second || c.Selection.IPAffinityMaxAge > 24*time.Hour {
		return errors.New("selection.ip_affinity_max_age must be between 1s and 24h")
	}
	byName := map[string]Group{}
	for _, g := range c.Groups {
		byName[g.Name] = g
	}
	scheduled := make(map[string]bool, len(c.LongConnection.Groups))
	for _, name := range c.LongConnection.Groups {
		if _, ok := byName[name]; !ok || scheduled[name] {
			return fmt.Errorf("long_connection.groups needs unique managed names, got %s", model.QuoteName(name))
		}
		scheduled[name] = true
	}
	for _, g := range c.Groups {
		if g.IPAffinity == "" {
			continue
		}
		peer, ok := byName[g.AffinityGroup()]
		if g.Mode != GroupModeSelector || !ok || peer.Mode != GroupModeSelector || c.Speed.TraceURL == "" {
			return fmt.Errorf("ip_affinity for %s needs trace_url and a managed selector reference (current or exact name)", model.QuoteName(g.Name))
		}
		if peer.Name != g.Name && peer.IPAffinity != "" && peer.AffinityGroup() != peer.Name {
			return fmt.Errorf("ip_affinity for %s needs an independent reference", model.QuoteName(g.Name))
		}
		if g.GoogleCountry != "" && peer.GoogleCountry != "" && g.GoogleCountry != peer.GoogleCountry {
			return fmt.Errorf("ip_affinity for %s conflicts with the peer's expected country", model.QuoteName(g.Name))
		}
	}
	return nil
}

func (c Config) validate() error {
	for name, code := range c.FlightMap.RouteRegions {
		if strings.TrimSpace(name) == "" || len(code) != 2 || code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' || code == "ZZ" {
			return errors.New("flight_map.route_regions needs an exact route name and uppercase two-letter region code")
		}
	}
	if err := localURL(c.Mihomo.Controller, false); err != nil {
		return fmt.Errorf("mihomo.controller: %w", err)
	}
	if err := localURL(c.Mihomo.TestProxy, true); err != nil {
		return fmt.Errorf("mihomo.test_proxy: %w", err)
	}
	s := c.Schedule
	if s.GoogleInterval <= 0 || s.GoogleRetry <= 0 || s.GoogleRetry > s.GoogleInterval {
		return errors.New("schedule.google_retry_interval must be positive and no longer than google_interval")
	}
	if s.HeartbeatInterval <= 0 || s.HeartbeatTimeout <= 0 || s.HeartbeatFailures < 1 || s.FullInterval <= 0 || s.ActiveInterval < 0 || s.RecheckDelay <= 0 || s.Cooldown < 0 || s.GeoInterval <= 0 {
		return errors.New("invalid schedule interval or heartbeat_failures")
	}
	if err := c.validateStability(); err != nil {
		return err
	}
	p := c.Selection
	if math.IsNaN(p.LatencyOutlierFactor) || math.IsInf(p.LatencyOutlierFactor, 0) || p.LatencyOutlierFactor != 0 && p.LatencyOutlierFactor < 1 {
		return errors.New("selection.latency_outlier_factor must be 0 or a finite number of at least 1")
	}
	if !pct(p.SevereDropPct) || p.SevereDropPct == 0 || p.SevereDropPct == 100 || !pct(p.NearBestPct) || p.SlowConfirmations < 2 || p.MaxAge <= 0 {
		return errors.New("invalid selection percentage, confirmations (minimum 2) or max_sample_age")
	}
	t := c.Speed
	if _, err := t.BenchTotalBytes(); err != nil {
		return err
	}
	if t.Timeout <= 0 || t.SweepBytes <= 0 || t.QuickBytes <= 0 || t.ConfirmBytes <= 0 || t.MonthlyBytes <= 0 || t.BillingDay < 1 || t.BillingDay > 28 || c.History.SamplesPerNode < 1 {
		return errors.New("invalid speedtest limits, billing_day or samples_per_node")
	}
	urls := []string{t.URL, t.LivenessURL, t.GeoURL}
	if t.TraceURL != "" {
		urls = append(urls, t.TraceURL)
	}
	for _, raw := range urls {
		u, e := url.Parse(raw)
		if e != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("probe URLs must be absolute HTTP(S) URLs")
		}
	}
	if c.Mihomo.TestGroup == "" {
		return errors.New("missing mihomo.test_group")
	}
	for front, follower := range p.FollowGroups {
		if strings.TrimSpace(front) == "" || strings.TrimSpace(follower) == "" || front == follower {
			return fmt.Errorf("selection.follow_groups needs two distinct group names, got %s -> %s", model.QuoteName(front), model.QuoteName(follower))
		}
		if front == c.Mihomo.TestGroup || follower == c.Mihomo.TestGroup {
			return fmt.Errorf("selection.follow_groups cannot use the dedicated test group %s", model.QuoteName(c.Mihomo.TestGroup))
		}
	}
	roles := map[string]bool{c.Mihomo.TestGroup: true}
	for _, g := range c.Groups {
		if g.Name == "" || g.MinMbps < 0 || math.IsNaN(g.MinMbps) || math.IsInf(g.MinMbps, 0) {
			return errors.New("invalid managed group")
		}
		switch g.Mode {
		case "", GroupModeChain:
			if g.Chain == "" {
				return fmt.Errorf("group %s needs chain in chain mode (use mode: selector for a standalone select group)", model.QuoteName(g.Name))
			}
		case GroupModeSelector:
			if g.Chain != "" || g.Direct != "" {
				return fmt.Errorf("group %s in selector mode must omit chain and direct", model.QuoteName(g.Name))
			}
		default:
			return fmt.Errorf("group %s has unknown mode %q (want chain or selector)", model.QuoteName(g.Name), g.Mode)
		}
		for _, name := range []string{g.Name, g.Chain, g.Direct} {
			if name == "" {
				continue
			}
			if roles[name] {
				return fmt.Errorf("duplicate group, chain or test target %s", model.QuoteName(name))
			}
			roles[name] = true
		}
		if _, err := regexp.Compile(g.Exclude); err != nil {
			return fmt.Errorf("%s exclude_regex: %w", g.Name, err)
		}
		if g.GeoProxy != "" || g.ExpectedGeo != "" {
			if err := localURL(g.GeoProxy, true); err != nil {
				return fmt.Errorf("geo_proxy for %s: %w", g.Name, err)
			}
			if g.ExpectedGeo == "" {
				return fmt.Errorf("missing expected_geo for %s", g.Name)
			}
		}
	}
	return nil
}

// BenchTotalBytes is the full reservation for one manual node.
func (s Speed) BenchTotalBytes() (int64, error) {
	if s.BenchStreams < 1 || s.BenchStreams > model.MaxDownloadStreams {
		return 0, fmt.Errorf("bench_streams must be from 1 to %d", model.MaxDownloadStreams)
	}
	if s.BenchBytesPerStream <= 0 || s.BenchBytesPerStream > math.MaxInt64/int64(s.BenchStreams) {
		return 0, errors.New("bench_bytes_per_stream must be positive and the per-node total must fit in int64")
	}
	return s.BenchBytesPerStream * int64(s.BenchStreams), nil
}

// DownloadProfile fingerprints the settings that affect throughput and probe
// reliability without persisting URLs which might contain private tokens.
func (c Config) DownloadProfile(streams int, totalBytes int64) model.DownloadProfile {
	settings := fmt.Sprintf("%s\x00%d\x00%s\x00%d", c.Speed.URL, c.Speed.Timeout, c.Speed.LivenessURL, c.Schedule.HeartbeatTimeout)
	return model.DownloadProfile{Streams: streams, TotalBytes: totalBytes, Target: fmt.Sprintf("%x", sha256.Sum256([]byte(settings)))}
}

// LatencyProbeKey identifies the HTTP 204 probe without retaining its URL.
// Download size, URL and stream count do not affect this latency history.
func (c Config) LatencyProbeKey() string {
	settings := fmt.Sprintf("%s\x00%d", c.Speed.LivenessURL, c.Schedule.HeartbeatTimeout)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(settings)))
}

func (c Config) validateStability() error {
	if c.AppWatch.Enabled && strings.TrimSpace(c.AppWatch.LogPath) == "" {
		return errors.New("app_watch.log_path is required when enabled")
	}
	p := c.Selection
	if !pct(p.ManualBandwidthPct) || p.ManualBandwidthPct == 0 || !(p.ManualLatencyPct >= 100 && p.ManualLatencyPct <= 10000) {
		return errors.New("manual_bandwidth_pct must be in (0,100], manual_latency_pct in [100,10000]")
	}
	l := c.LongConnection
	if l.Interval != 0 && l.Interval < time.Minute || l.Idle < time.Second || l.Idle > 10*time.Minute || l.Timeout < time.Second || l.Timeout > time.Minute || l.PingInterval != 0 && (l.PingInterval < time.Second || l.PingInterval >= l.Idle) || len(l.Targets) == 0 || len(l.Targets) > 8 {
		return errors.New("long_connection: require 1–8 targets, interval 0 or >=1m, idle 1s–10m, timeout 1s–1m and ping_interval 0 or 1s to less than idle")
	}
	seen := map[string]bool{}
	for _, raw := range l.Targets {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" || strings.ContainsAny(u.Hostname(), " %\r\n\t") || strings.HasSuffix(u.Host, ":") {
			return errors.New("long_connection.targets must be HTTPS origins without credentials, parameters or paths")
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return errors.New("invalid long_connection target port")
			}
		}
		key := strings.ToLower(strings.TrimSuffix(u.Host, ":443"))
		if seen[key] {
			return errors.New("duplicate long_connection target")
		}
		seen[key] = true
	}
	// A follower is never a second owner, another primary, or a selector used by the probe.
	roles := map[string]bool{c.Mihomo.TestGroup: true}
	for _, g := range c.Groups {
		roles[g.Name] = true
		roles[g.Direct] = true
		roles[g.Chain] = true
	}
	for a, b := range p.FollowGroups {
		roles[b] = true
		roles[a] = true
	}
	for _, g := range c.Groups {
		if g.Follow == "" {
			continue
		}
		if g.Mode != GroupModeSelector || strings.TrimSpace(g.Follow) == "" || roles[g.Follow] || p.GoogleCountry[g.Follow] != "" || p.FollowGroups[g.Name] != "" {
			return fmt.Errorf("invalid or conflicting follow_group for %s: specify one unowned selector per primary", model.QuoteName(g.Name))
		}
		roles[g.Follow] = true
	}
	return nil
}

func (g Group) Excluded(node string) bool {
	if g.Exclude == "" {
		return false
	}
	match, err := regexp.MatchString(g.Exclude, node)
	return err != nil || match
}

func pct(v float64) bool { return v >= 0 && v <= 100 }

func localURL(raw string, proxy bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Port() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("expected a loopback URL with an explicit port")
	}
	permitted := u.Scheme == "http" || (!proxy && u.Scheme == "https") || (proxy && (u.Scheme == "socks5" || u.Scheme == "socks5h"))
	if ip := net.ParseIP(u.Hostname()); !permitted || (u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())) {
		return errors.New("unsupported scheme or non-loopback address")
	}
	return nil
}

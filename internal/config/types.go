package config

import (
	"math"
	"slices"
	"time"
)

const AutoNotificationHelper = "auto"

const (
	GroupModeChain    = "chain"
	GroupModeSelector = "selector"
)

type LongConnection struct {
	Groups       []string      `yaml:"groups"`
	Interval     time.Duration `yaml:"interval"`
	Idle         time.Duration `yaml:"idle"`
	Timeout      time.Duration `yaml:"timeout"`
	PingInterval time.Duration `yaml:"ping_interval"`
	Targets      []string      `yaml:"targets"`
}

// Scheduled limits periodic idle tests only. Interactive probes remain available in all managed groups.
func (l LongConnection) Scheduled(group string) bool {
	return l.Interval > 0 && (len(l.Groups) == 0 || slices.Contains(l.Groups, group))
}

type AppWatch struct {
	Enabled bool   `yaml:"enabled"`
	LogPath string `yaml:"log_path"`
}

type Config struct {
	LongConnection LongConnection `yaml:"long_connection"`
	AppWatch       AppWatch       `yaml:"app_watch"`
	Mihomo         Core           `yaml:"mihomo"`
	Schedule       Schedule       `yaml:"schedule"`
	Speed          Speed          `yaml:"speedtest"`
	Selection      Selection      `yaml:"selection"`
	History        History        `yaml:"history"`
	FlightMap      FlightMap      `yaml:"flight_map"`
	Notifications  Notifications  `yaml:"notifications"`
	Groups         []Group        `yaml:"groups"`
}
type Core struct {
	Controller      string `yaml:"controller"`
	Secret          string `yaml:"secret"`
	ConfigPath      string `yaml:"config_path"`
	StableBinary    string `yaml:"stable_binary"`
	AllowPrerelease bool   `yaml:"allow_prerelease"`
	TestGroup       string `yaml:"test_group"`
	TestProxy       string `yaml:"test_proxy"`
}
type Schedule struct {
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
	HeartbeatTimeout  time.Duration `yaml:"heartbeat_timeout"`
	HeartbeatFailures int           `yaml:"heartbeat_failures"`
	FullInterval      time.Duration `yaml:"full_interval"`
	ActiveInterval    time.Duration `yaml:"active_interval"`
	RecheckDelay      time.Duration `yaml:"recheck_delay"`
	Cooldown          time.Duration `yaml:"cooldown"`
	GeoInterval       time.Duration `yaml:"geo_interval"`
	GoogleInterval    time.Duration `yaml:"google_interval"`
	GoogleRetry       time.Duration `yaml:"google_retry_interval"`
}
type Speed struct {
	LegacyStreams       *int          `yaml:"streams_per_node,omitempty"`
	BenchStreams        int           `yaml:"bench_streams"`
	BenchBytesPerStream int64         `yaml:"bench_bytes_per_stream"`
	URL                 string        `yaml:"url"`
	LivenessURL         string        `yaml:"liveness_url"`
	GeoURL              string        `yaml:"geo_url"`
	TraceURL            string        `yaml:"trace_url"`
	Timeout             time.Duration `yaml:"timeout"`
	SweepBytes          int64         `yaml:"sweep_bytes"`
	QuickBytes          int64         `yaml:"quick_bytes"`
	ConfirmBytes        int64         `yaml:"confirm_bytes"`
	MonthlyBytes        int64         `yaml:"monthly_bytes"`
	AllowOverBudget     bool          `yaml:"allow_over_budget"`
	BillingDay          int           `yaml:"billing_day"`
}

// ReservationLimit is the ledger ceiling, not the displayed monthly budget.
// Even when overage is allowed, reservations must fit in the byte counter.
func (s Speed) ReservationLimit() int64 {
	if s.AllowOverBudget && s.MonthlyBytes > 0 {
		return math.MaxInt64
	}
	return s.MonthlyBytes
}

type Selection struct {
	IPAffinityMaxAge     time.Duration     `yaml:"ip_affinity_max_age"`
	ManualBandwidthPct   float64           `yaml:"manual_bandwidth_pct"`
	ManualLatencyPct     float64           `yaml:"manual_latency_pct"`
	SevereDropPct        float64           `yaml:"severe_drop_pct"`
	NearBestPct          float64           `yaml:"near_best_pct"`
	LatencyOutlierFactor float64           `yaml:"latency_outlier_factor"`
	SlowConfirmations    int               `yaml:"slow_confirmations"`
	SyncDirect           bool              `yaml:"sync_direct_on_warp_switch"`
	FollowGroups         map[string]string `yaml:"follow_groups"`
	GoogleCountry        map[string]string `yaml:"google_country"`
	MaxAge               time.Duration     `yaml:"max_sample_age"`
}

// LinkedSelector resolves the configured direct peer, including independent
// selectors that used to follow the front.
func (s Selection) LinkedSelector(g Group) string {
	if g.Follow != "" {
		return g.Follow
	}
	name := s.FollowGroups[g.Name]
	if name == "" && g.Mode != GroupModeSelector {
		name = g.Direct
	}
	return name
}

// Follower returns the selector to mirror after a verified primary change.
func (s Selection) Follower(g Group) string {
	if g.Follow != "" {
		return g.Follow
	}
	if !s.SyncDirect {
		return ""
	}
	name := s.LinkedSelector(g)
	// A protected selector owns its recovery, even with an older follow
	// mapping still present in the YAML.
	if s.GoogleCountry[name] != "" {
		return ""
	}
	return name
}

type History struct {
	File           string `yaml:"file"`
	SamplesPerNode int    `yaml:"samples_per_node"`
}
type FlightMap struct {
	RecordHistory      bool   `yaml:"record_history"`
	RecordMatchDetails bool   `yaml:"record_match_details"`
	CountryDB          string `yaml:"country_database"`
	// Second location for a relative country_database, beside the Mihomo config.
	CoreRelativeCountryDB string            `yaml:"-"`
	RouteRegions          map[string]string `yaml:"route_regions"`
}

func (m FlightMap) MatchDetailsEnabled() bool {
	return m.RecordHistory && m.RecordMatchDetails
}

type Notifications struct {
	Enabled           bool   `yaml:"enabled"`
	Summary           bool   `yaml:"summary"`
	Switch            bool   `yaml:"switch"`
	Region            bool   `yaml:"region"`
	ExitChange        bool   `yaml:"exit_change"`
	StabilityRecovery bool   `yaml:"stability_recovery"`
	Helper            string `yaml:"helper"`
}
type Group struct {
	IPAffinity    string  `yaml:"ip_affinity"`
	Follow        string  `yaml:"follow_group"`
	Name          string  `yaml:"name"`
	Mode          string  `yaml:"mode"`
	Chain         string  `yaml:"chain"`
	Direct        string  `yaml:"direct"`
	GeoProxy      string  `yaml:"geo_proxy"`
	ExpectedGeo   string  `yaml:"expected_geo"`
	StrictGeo     bool    `yaml:"strict_geo"`
	Exclude       string  `yaml:"exclude_regex"`
	MinMbps       float64 `yaml:"min_mbps"`
	GoogleCountry string  `yaml:"-"`
}

// AffinityGroup is a read-only reference, never a selector to write.
func (g Group) AffinityGroup() string {
	if g.IPAffinity == "current" {
		return g.Name
	}
	return g.IPAffinity
}

// ProbeTarget is the live Mihomo route to verify after a selection.
func (g Group) ProbeTarget() string {
	if g.Mode == GroupModeSelector {
		return g.Name
	}
	return g.Chain
}

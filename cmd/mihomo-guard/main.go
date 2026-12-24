// Command mihomo-guard maintains bandwidth-aware managed selectors for Mihomo.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/lonelygo/mi-guard/internal/adhoc"
	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/flight"
	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/mihomo"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/notify"
	"github.com/lonelygo/mi-guard/internal/policy"
)

const usage = `mihomo-guard <command> [-c guard.yaml]

  -v, --version  Print the mihomo-guard version
  -h, --help     Show this help (use <command> --help for its options)

  init          Write a new guard configuration
  validate      Validate guard and local Mihomo wiring offline, without contacting the controller
  control       Pin, pause or resume automatic selection for one managed group
  stability     Read connection stability events, or --probe -g GROUP via the isolated selector
  check         Verify wiring and show live availability, current member, latency, bandwidth and tenure
  status        Show current groups and accounted usage (--probe for fresh checks)
  history       Print recorded usage, samples, selections and decisions (--decision ID for one event)
  scoreboard    Read exit and node scores as JSON or --csv (--days 1..93). --survey -g GROUP checks a direct group
  egress        Observe the public exit IP for a group or node (--list for available routes)
  exit-map      Read observed exit IPs, latest measurements and changes. --survey -g GROUP runs isolated probes
  map-context   Print read-only map routing, managed-route evidence and decision history as JSON
  map-action    Preview or execute an exact map action as JSON/NDJSON
  flights       Show regional live connections and observed traffic history (--watch to follow)
  bench         Measure managed groups, or use -g GROUP, --node NAME, -f REGEXP
                --source FILE|URL measures an ad-hoc provider using the installed core
                --apply selects or keeps a measured member of a manual selector
  daemon        Run heartbeats, capped speed checks and failover
  notify-setup  Request macOS notification permission for the bundled helper
`

// Release packages set this from the same version used for the archive and app.
var releaseVersion string

func buildVersion() string {
	if releaseVersion != "" {
		return releaseVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}

type stringsFlag []string

func (f *stringsFlag) String() string { return strings.Join(*f, ", ") }
func (f *stringsFlag) Set(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("empty value")
	}
	*f = append(*f, s)
	return nil
}

type benchOptions struct {
	bytes, bytesPerStream int64
	streams               int
	group, filter         string
	nodes, sources        stringsFlag
	apply                 bool
}

func (o *benchOptions) configureDownloads(speed *config.Speed, flags *flag.FlagSet) error {
	set := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["bytes"] && set["bytes-per-stream"] {
		return errors.New("choose either --bytes (per node) or --bytes-per-stream")
	}
	if set["streams"] {
		if o.streams < 1 || o.streams > model.MaxDownloadStreams {
			return fmt.Errorf("--streams must be from 1 to %d", model.MaxDownloadStreams)
		}
		speed.BenchStreams = o.streams
	}
	if set["bytes"] {
		if o.bytes < int64(speed.BenchStreams) {
			return errors.New("--bytes must provide at least one byte per stream")
		}
		return nil
	}
	if set["bytes-per-stream"] {
		speed.BenchBytesPerStream = o.bytesPerStream
	}
	var err error
	o.bytes, err = speed.BenchTotalBytes()
	if err != nil && set["bytes-per-stream"] {
		return fmt.Errorf("--bytes-per-stream: %w", err)
	}
	o.bytesPerStream = speed.BenchBytesPerStream
	return err
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !cleanInterrupt(err) {
		fmt.Fprintln(os.Stderr, "mihomo-guard:", err)
		os.Exit(1)
	}
}

// A clean Ctrl+C exits successfully; a failed selector restore or budget
// settlement joined to that cancellation must still be reported.
func cleanInterrupt(err error) bool {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range multi.Unwrap() {
			if !cleanInterrupt(cause) {
				return false
			}
		}
		return true
	}
	if cause := errors.Unwrap(err); cause != nil {
		return cleanInterrupt(cause)
	}
	return errors.Is(err, context.Canceled)
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	cmd := args[0]
	if cmd == "-v" || cmd == "--version" {
		fmt.Println("mihomo-guard", buildVersion())
		return nil
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: mihomo-guard %s [options]\n", cmd)
		fs.PrintDefaults()
	}
	var help bool
	fs.BoolVar(&help, "h", false, "show this command's help")
	fs.BoolVar(&help, "help", false, "show this command's help")
	path := config.DefaultPath()
	fs.StringVar(&path, "c", path, "guard YAML file")
	fs.StringVar(&path, "config", path, "guard YAML file")
	var opt benchOptions
	var live bool
	var watch, connections bool
	var decisionID string
	var exits egressOptions
	var atlas exitMapOptions
	var scores scoreOptions
	var controls controlOptions
	var stability stabilityOptions
	var mapRange, mapGroup, matchRoute string
	var matchPage int
	var mapAction mapActionOptions
	switch cmd {
	case "bench":
		fs.Int64Var(&opt.bytes, "bytes", 0, "total download bytes per node, shared across streams (overrides the per-stream cap)")
		fs.Int64Var(&opt.bytesPerStream, "bytes-per-stream", 0, "download byte cap for each stream (from config, initially 4 MiB)")
		fs.IntVar(&opt.streams, "streams", 0, "parallel downloads per node (1–8, from config, initially 4)")
		fs.StringVar(&opt.group, "g", "", "group or dialer chain; exact name or unique substring")
		fs.StringVar(&opt.group, "group", "", "group or dialer chain; exact name or unique substring")
		fs.StringVar(&opt.filter, "f", "", "node name regexp")
		fs.StringVar(&opt.filter, "filter", "", "node name regexp")
		fs.Var(&opt.nodes, "node", "exact node name (repeatable)")
		fs.Var(&opt.sources, "source", "local or HTTP(S) provider YAML (repeatable)")
		fs.BoolVar(&opt.apply, "apply", false, "select or keep the best eligible member; automatic groups are measured only")
	case "control":
		fs.StringVar(&controls.group, "g", "", "exact primary selector name")
		fs.StringVar(&controls.group, "group", "", "exact primary selector name")
		fs.StringVar(&controls.mode, "mode", "", "pin, pause or resume")
		fs.DurationVar(&controls.ttl, "for", 0, "pin duration, for example 15m or 1h (1s to 24h)")
		fs.StringVar(&controls.expected, "expected", "", "only pin if the current node still matches this exact name")
		fs.BoolVar(&controls.allowHard, "allow-hard-failure", false, "allow failover after repeated heartbeat failures while pinned")
	case "stability":
		fs.StringVar(&stability.group, "g", "", "exact primary selector name")
		fs.StringVar(&stability.group, "group", "", "exact primary selector name")
		fs.StringVar(&stability.node, "node", "", "one exact direct member, including observation-only nodes")
		fs.IntVar(&stability.days, "days", 7, "history window in days, 1 to 93")
		fs.BoolVar(&stability.probe, "probe", false, "test via the isolated selector (uses quota, no production change)")
		fs.BoolVar(&stability.report, "report", false, "with --probe, return a dashboard report with partial results and a diagnostic")
		fs.DurationVar(&stability.ping, "ping-interval", 0, "override periodic HTTP/2 PING interval for this test (0 for silent)")
	case "status":
		fs.BoolVar(&live, "probe", false, "also probe managed live-path liveness and configured geography")
	case "flights":
		fs.BoolVar(&watch, "watch", false, "follow regional connections and history as newline-delimited JSON")
		fs.BoolVar(&connections, "connections", false, "include live destinations, connection counters and per-hop usage; --watch samples every second")
	case "history":
		fs.StringVar(&decisionID, "decision", "", "include a specific recorded decision by ID")
	case "scoreboard":
		fs.IntVar(&scores.days, "days", 7, "rolling window in days, 1 to 93")
		fs.StringVar(&scores.group, "g", "", "exact managed selector name")
		fs.StringVar(&scores.group, "group", "", "exact managed selector name")
		fs.BoolVar(&scores.csv, "csv", false, "export a node summary as CSV instead of JSON")
		fs.BoolVar(&scores.survey, "survey", false, "check the selected direct group via isolated probes (uses quota; does not change production)")
	case "exit-map":
		fs.BoolVar(&atlas.survey, "survey", false, "survey the direct members of one exact group (uses quota)")
		fs.StringVar(&atlas.group, "g", "", "exact group for a one-time survey")
		fs.StringVar(&atlas.group, "group", "", "exact group for a one-time survey")
		fs.StringVar(&atlas.event, "event", "", "include a specific address change")
	case "egress":
		fs.BoolVar(&exits.list, "list", false, "list live groups and observable nodes without contacting the trace endpoint")
		fs.BoolVar(&exits.googleCountry, "google-country", false, "also observe the anonymous Google Terms country on the currently selected exit")
		fs.StringVar(&exits.group, "g", "", "exact group name from --list")
		fs.StringVar(&exits.group, "group", "", "exact group name from --list")
		fs.StringVar(&exits.node, "node", "", "observe this direct group member (defaults to the current selection)")
	case "map-context":
		fs.StringVar(&mapRange, "range", "live", "evidence range: live, day, week or month")
		fs.StringVar(&mapGroup, "group", "", "exact configured managed group (optional)")
		fs.StringVar(&matchRoute, "match-route", "", "read only the local MATCH details for a historical flight matchKey")
		fs.IntVar(&matchPage, "match-page", 0, "zero-based page of historical MATCH details")
	case "map-action":
		fs.StringVar(&mapAction.op, "op", "plan", "operation: plan, quick, bench or select")
		fs.StringVar(&mapAction.group, "g", "", "exact live selector or configured chain alias")
		fs.StringVar(&mapAction.group, "group", "", "exact live selector or configured chain alias")
		fs.StringVar(&mapAction.node, "node", "", "exact physical node (required for quick and select; optional for bench)")
		fs.StringVar(&mapAction.token, "token", "", "preview token returned by --op plan")
	case "init", "check", "validate", "daemon", "notify-setup":
	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, usage)
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if help {
		fs.SetOutput(os.Stdout)
		fs.Usage()
		return nil
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments %q", fs.Args())
	}
	if cmd == "init" {
		if err := config.WriteExample(path); err != nil {
			return err
		}
		fmt.Println(path)
		return nil
	}
	if cmd == "control" {
		return writeControl(ctx, os.Stdout, path, controls)
	}
	if cmd == "stability" {
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "ping-interval" {
				stability.pingSet = true
			}
		})
		return writeStability(ctx, os.Stdout, path, stability)
	}
	if cmd == "history" {
		return writeDashboardHistoryForDecision(os.Stdout, path, decisionID)
	}
	if cmd == "scoreboard" {
		return writeScoreboard(ctx, os.Stdout, path, scores, time.Now())
	}
	if cmd == "egress" {
		return writeEgress(ctx, os.Stdout, path, exits)
	}
	if cmd == "exit-map" {
		return writeExitMap(ctx, os.Stdout, path, atlas)
	}
	if cmd == "map-context" {
		if matchRoute != "" || matchPage != 0 {
			if mapGroup != "" {
				return errors.New("--match-route cannot be combined with --group")
			}
			return writeMatchContext(ctx, os.Stdout, path, mapRange, matchRoute, matchPage, time.Now())
		}
		return writeMapContext(ctx, os.Stdout, path, mapRange, mapGroup, time.Now())
	}
	if cmd == "map-action" {
		return runMapAction(ctx, os.Stdout, path, mapAction)
	}
	c, err := config.Load(path)
	if err != nil {
		return err
	}
	if cmd == "bench" {
		if err := opt.configureDownloads(&c.Speed, fs); err != nil {
			return err
		}
	}
	if cmd == "validate" {
		if len(c.Groups) == 0 {
			return errors.New("no managed groups configured")
		}
		f, err := config.ReadCoreFile(c.Mihomo.ConfigPath)
		if err != nil {
			return err
		}
		if err = f.CheckBench(c.Mihomo); err != nil {
			return err
		}
		if err = f.CheckManaged(c.Groups); err != nil {
			return err
		}
		fmt.Printf("OK · %d 个纳管主组，已离线核对配置与监听映射\n", len(c.Groups))
		return nil
	}
	if cmd == "notify-setup" {
		return notify.Authorize(ctx, c.Notifications.Helper)
	}
	var progress *benchProgress
	if cmd == "bench" {
		progress = newBenchProgress(os.Stderr, sharedBenchTerminal(os.Stdout, os.Stderr))
		defer progress.close()
	}
	if len(opt.sources) > 0 {
		if opt.apply || opt.group != "" {
			return errors.New("--source measures provider nodes; use --filter or --node to restrict the list")
		}
		var stop func()
		c, stop, err = adhoc.Start(ctx, c, opt.sources)
		if err != nil {
			return err
		}
		defer stop()
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	sender := notify.New(c.Notifications, path, log)
	defer sender.Close()
	r := &guard.Runner{Cfg: c, Core: mihomo.New(c.Mihomo.Controller, c.Mihomo.Secret), Store: history.New(c.History.File, c.History.SamplesPerNode, c.Speed.BillingDay),
		Notify: sender.Send, NotifyEvent: sender.SendEvent, TryNotifyEvent: sender.TrySendEvent, Log: log}
	if cmd == "status" {
		return status(ctx, r, live)
	}
	if cmd == "flights" {
		monitor := flight.New(c, r.Core)
		defer monitor.Close()
		return monitor.Display(ctx, r.Store, os.Stdout, watch, connections)
	}
	f, err := config.ReadCoreFile(c.Mihomo.ConfigPath)
	if err != nil {
		return err
	}
	if err = f.CheckBench(c.Mihomo); err != nil {
		return err
	}
	if cmd == "daemon" || cmd == "check" {
		if err = f.CheckManaged(c.Groups); err != nil {
			return err
		}
	}
	switch cmd {
	case "check":
		return check(ctx, r)
	case "daemon":
		if len(c.Groups) == 0 {
			return errors.New("daemon needs at least one managed group")
		}
		return r.Store.WithLock(ctx, "daemon", func() error {
			collectorCtx, cancel := context.WithCancel(ctx)
			expired := make(chan struct{})
			go func() {
				defer close(expired)
				flight.MaintainMatchHistory(collectorCtx, r.Store, log)
			}()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if !c.FlightMap.RecordHistory {
					return
				}
				monitor := flight.New(c, r.Core)
				defer monitor.Close()
				monitor.Record(collectorCtx, r.Store, log)
			}()
			err := r.Daemon(ctx)
			cancel()
			<-done
			<-expired
			return err
		})
	case "bench":
		return bench(ctx, r, f, opt, progress)
	}
	return nil
}

func status(ctx context.Context, r *guard.Runner, live bool) error {
	v, err := r.Core.Version(ctx)
	if err != nil {
		return err
	}
	all, err := r.Core.Proxies(ctx)
	if err != nil {
		return err
	}
	s, err := r.Store.Snapshot(ctx)
	if err != nil {
		return err
	}
	policy := "hard limit"
	if r.Cfg.Speed.AllowOverBudget {
		policy = "overage allowed"
	}
	fmt.Printf("Mihomo %s | budget %d / %d bytes (%s) | %d bandwidth samples\n", v, s.UsedBytes, r.Cfg.Speed.MonthlyBytes, policy, len(s.Samples))
	out := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	controls, err := r.Store.Controls()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "GROUP\tCURRENT\tMEMBERS\tPROBE\tSELECTION")
	for _, g := range r.Cfg.Groups {
		direct := r.Cfg.Selection.LinkedSelector(g)
		if r.Cfg.Selection.GoogleCountry[direct] != "" {
			direct = "" // Already listed as an independently monitored group.
		}
		for _, name := range []string{g.Name, direct} {
			if name == "" {
				continue
			}
			p, ok := all[name]
			if !ok {
				fmt.Fprintf(out, "%s\t(missing)\t0\t-\t-\n", name)
				continue
			}
			label := "-"
			if name == g.Name {
				label = g.ProbeTarget()
				if g.GoogleCountry != "" {
					label += " (Google " + g.GoogleCountry + ")"
				}
			}
			selection := "linked"
			if name == g.Name {
				selection = "auto"
				c := controls[name]
				switch {
				case c.Mode == "pause":
					selection = "paused"
				case c.Mode == "pin" && c.Node == p.Now:
					selection = "fixed until " + c.Until.Local().Format("01-02 15:04:05")
					if c.AllowHardFailure {
						selection += " (outage recovery)"
					}
				case c.ManualNode != "" && c.ManualNode == p.Now:
					selection = fmt.Sprintf("manual (%.0f%% / %.0f%%)", r.Cfg.Selection.ManualBandwidthPct, r.Cfg.Selection.ManualLatencyPct)
				}
				if g.Excluded(p.Now) {
					selection += " (probe only)"
				}
				if follow := r.Cfg.Selection.Follower(g); follow != "" {
					selection += " → " + displayText(follow)
				}
			}
			fmt.Fprintf(out, "%s\t%s\t%d\t%s\t%s\n", name, p.Now, len(p.All), label, selection)
		}
	}
	if err := out.Flush(); err != nil {
		return err
	}
	if live {
		for _, g := range r.Cfg.Groups {
			target := g.ProbeTarget()
			ms, e := r.Core.Delay(ctx, target, r.Cfg.Speed.LivenessURL, r.Cfg.Schedule.HeartbeatTimeout)
			if e != nil {
				fmt.Printf("%s heartbeat: %v\n", target, e)
			} else {
				fmt.Printf("%s heartbeat: %d ms\n", target, ms)
			}
			if g.GoogleCountry != "" {
				obs, err := r.ObserveCurrentExitRegions(ctx, g.Name)
				if err != nil {
					fmt.Printf("%s Google country unavailable: %v\n", target, err)
					continue
				}
				actual := "unknown"
				if obs.Google != nil && obs.Google.Status == history.GoogleRegionObserved {
					actual = obs.Google.Country
				} else if obs.Google != nil {
					actual += " (" + obs.Google.Reason + ")"
				}
				fmt.Printf("%s google=%s expected=%s ip=%s trace=%s\n", target, actual, g.GoogleCountry, obs.IP, obs.Country)
			} else if g.GeoProxy != "" {
				geo, e := r.ExitStatus(ctx, g)
				fmt.Printf("%s geo_ok=%t domain=%s ip=%s colo=%s loc=%s", target, geo.OK, geo.Domain, geo.IP, geo.Colo, geo.Loc)
				if e != nil {
					fmt.Printf(" error=%v", e)
				}
				fmt.Println()
			}
		}
	}
	return nil
}

func checkManagedGroup(ctx context.Context, r *guard.Runner, g config.Group) ([]string, error) {
	primary, err := r.Core.Proxy(ctx, g.Name)
	if err != nil {
		return nil, err
	}
	if primary.Type != "Selector" {
		return nil, fmt.Errorf("invalid live target %s: got %s, want Selector", g.Name, primary.Type)
	}
	if g.Mode != config.GroupModeSelector {
		chain, chainErr := r.Core.Proxy(ctx, g.Chain)
		if chainErr != nil {
			return nil, chainErr
		}
		if chain.Name != g.Chain || chain.Dialer != g.Name {
			return nil, fmt.Errorf("invalid live target %s", g.Name)
		}
	}
	target := g.ProbeTarget()
	if g.GeoProxy != "" {
		if err := r.CheckIngress(ctx, g.GeoProxy, r.Cfg.Speed.GeoURL, target); err != nil {
			return nil, fmt.Errorf("cannot verify live geo listener %s for %s: %w", g.GeoProxy, model.QuoteName(target), err)
		}
	}
	return r.ProbeCandidates(ctx, g.Name)
}

func bench(ctx context.Context, r *guard.Runner, wiring *config.CoreFile, o benchOptions, progress *benchProgress) error {
	re, err := regexp.Compile(o.filter)
	if err != nil {
		return fmt.Errorf("--filter: %w", err)
	}
	var queries []string
	switch {
	case o.group != "":
		queries = []string{o.group}
	case len(o.nodes) > 0 || o.filter != "" || len(o.sources) > 0:
		if o.apply {
			return errors.New("use -g GROUP with --apply when filtering nodes")
		}
		queries = []string{r.Cfg.Mihomo.TestGroup}
	default:
		for _, g := range r.Cfg.Groups {
			queries = append(queries, g.Name)
		}
	}
	if len(queries) == 0 {
		return errors.New("choose a group, --filter or --node")
	}
	var targets []guard.BenchTarget
	members := make(map[string][]string)
	var nodes []string
	var groupLabels []string
	for _, query := range queries {
		target, err := r.ResolveBenchTarget(ctx, query)
		if err != nil {
			return err
		}
		name := target.Group.Name
		if o.group == "" && name != query {
			return fmt.Errorf("configured selector %s was not found by its exact name", model.QuoteName(query))
		}
		if o.apply {
			if name == r.Cfg.Mihomo.TestGroup {
				return errors.New("the dedicated test selector cannot be an --apply target")
			}
			if _, managed := r.Managed(name); managed && target.Type == "Selector" {
				if err := wiring.CheckManaged([]config.Group{target.Group}); err != nil {
					return err
				}
			}
		}
		label := fmt.Sprintf("测速组 %s (%s)", displayText(name), displayText(target.Type))
		if target.Group.Chain != "" {
			label = fmt.Sprintf("%s → 前置组 %s", displayText(target.Group.Chain), displayText(name))
		}
		groupLabels = append(groupLabels, label)
		if progress.stop == nil && (target.Group.Chain != "" || o.group != "") {
			fmt.Fprintln(progress.out, label)
		}
		names, err := r.BenchCandidates(ctx, target, o.apply)
		if err != nil {
			return err
		}
		target.LatencyGate, err = r.GroupLatencyGate(name)
		if err != nil {
			return err
		}
		for _, n := range names {
			if re.MatchString(n) && (len(o.nodes) == 0 || slices.Contains(o.nodes, n)) {
				members[name] = append(members[name], n)
				nodes = append(nodes, n)
			}
		}
		targets = append(targets, target)
	}
	for _, exact := range o.nodes {
		if !slices.Contains(nodes, exact) {
			return fmt.Errorf("node %s is missing or filtered out", model.QuoteName(exact))
		}
	}
	if len(nodes) == 0 {
		return errors.New("no matching physical candidates")
	}
	var past history.Snapshot
	if o.apply {
		past, err = r.Store.Snapshot(ctx)
		if err != nil {
			return err
		}
	}
	endpoint, err := url.Parse(r.Cfg.Speed.URL)
	if err != nil {
		return err
	}
	progress.describe(strings.Join(groupLabels, " · "), displayText(endpoint.Host), r.Cfg.Speed.BenchStreams, o, r.Cfg.Speed.Timeout)
	results, scanErr := r.ScanWithProgress(ctx, nodes, "bench", o.bytes, progress.update)
	progress.close()
	progress.printFinal(os.Stdout, results, scanErr)
	if scanErr != nil {
		return scanErr
	}
	var latencyErr error
	for i := range targets {
		target := &targets[i]
		name := target.Group.Name
		if name == r.Cfg.Mihomo.TestGroup {
			continue
		}
		for _, sample := range results {
			if slices.Contains(members[name], sample.Node) {
				target.Evidence = append(target.Evidence, sample)
			}
		}
		printLatencyGate(os.Stderr, name, target.LatencyGate, target.Evidence)
		if err := r.RecordGroupLatencies(ctx, name, target.Evidence); err != nil {
			latencyErr = errors.Join(latencyErr, fmt.Errorf("record latency round for %s: %w", model.QuoteName(name), err))
		}
	}
	if latencyErr != nil {
		return latencyErr
	}
	if o.apply {
		followed := make(map[string]bool)
		for _, target := range targets {
			name := target.Group.Name
			if followed[name] {
				continue
			}
			eligible := target.LatencyGate.Filter(target.Evidence)
			if target.Group.Exclude != "" {
				eligible = slices.DeleteFunc(slices.Clone(eligible), func(s model.Sample) bool { return target.Group.Excluded(s.Node) })
			}
			ranked := policy.Rank(target.Current, eligible, past.Samples, r.Cfg.Selection.NearBestPct)
			target.History = past.Samples
			outcomes, err := r.ApplyBenchTarget(ctx, target, ranked)
			for i, outcome := range outcomes {
				if i > 0 {
					fmt.Print("随动 · ")
					if outcome.Action == "switched" || outcome.Action == "kept" {
						followed[outcome.Group] = true
					}
				}
				printSelection(outcome)
			}
			if err != nil {
				return err
			}
		}
	}
	if !slices.ContainsFunc(results, func(s model.Sample) bool { return s.Mbps > 0 && s.Error == "" }) {
		return errors.New("all measured candidates failed")
	}
	return nil
}

func printSelection(result guard.SelectionResult) {
	name := displayText(result.Group)
	reason := displayText(result.Reason)
	note := ""
	if reason != "" {
		note = "（" + reason + "）"
	}
	switch result.Action {
	case "switched":
		fmt.Printf("切换 %s：%s → %s%s\n", name, displayText(result.Before), displayText(result.After), note)
	case "kept":
		fmt.Printf("保持 %s：%s%s\n", name, displayText(result.After), note)
	case "skipped":
		fmt.Printf("跳过 %s：%s\n", name, reason)
	}
}

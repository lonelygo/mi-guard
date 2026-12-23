package guard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

// ExitTarget is one selector whose final public exit can be observed without
// changing a production selector. Nodes lists the exact direct leaves that can
// be inspected through a pinned loopback listener or the isolated benchmark
// selector.
type ExitTarget struct {
	survey    bool
	benchOnly bool
	Group     string
	Chain     string
	Current   string
	Nodes     []string
	Managed   bool
	Issue     string
}

const (
	ExitIssueFixedListenerRequired = "fixed-listener-required"
	ExitIssueRouteUnavailable      = "route-unavailable"
)

var (
	ErrExitUnavailable   = errors.New("exit observation is unavailable")
	ErrExitConfiguration = errors.New("exit observation is not configured")
	ErrExitListener      = errors.New("exit observation needs a fixed local listener")
	ErrExitNoPublicIP    = errors.New("exit observation found no public address")
	ErrExitChanged       = errors.New("route selection changed during exit observation")
	ErrExitRestore       = errors.New("could not restore isolated exit observer")
	ErrExitPersistence   = errors.New("could not store exit observation")
)

// ExitTargets lists managed chains and ordinary regional selectors that have
// at least one safely observable direct physical member.
func (r *Runner) ExitTargets(ctx context.Context) ([]ExitTarget, error) {
	all, err := r.Core.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	coreFile, err := config.ReadCoreFile(r.Cfg.Mihomo.ConfigPath)
	if err != nil {
		return nil, errors.Join(ErrExitConfiguration, fmt.Errorf("read serving core routing metadata: %w", err))
	}
	bench := all[r.Cfg.Mihomo.TestGroup]
	benchMembers := make(map[string]bool, len(bench.All))
	// The static listener is revalidated immediately before any mutation. Keep
	// catalog discovery useful when the file drifted so ObserveExit can return
	// the precise configuration error instead of pretending the group vanished.
	benchReady := bench.Type == "Selector" && validateBenchIsolation(all, r.Cfg.Mihomo.TestGroup) == nil
	if benchReady {
		for _, name := range bench.All {
			benchMembers[name] = true
		}
	}

	managed := make(map[string]config.Group, len(r.Cfg.Groups))
	rows := make([]ExitTarget, 0, len(r.Cfg.Groups))
	for _, group := range r.Cfg.Groups {
		managed[group.Name] = group
		selector, ok := all[group.Name]
		row := ExitTarget{Group: group.Name, Chain: group.Chain, Managed: true}
		if group.Chain != "" {
			if !ok || selector.Type != "Selector" || selector.Now == "" {
				row.Issue = ExitIssueRouteUnavailable
				rows = append(rows, row)
				continue
			}
			row.Current = selector.Now
			chain, found := all[group.Chain]
			front, frontFound := all[selector.Now]
			if !found || !physical(chain) || chain.Dialer != group.Name || !frontFound || !physical(front) || front.Dialer != "" {
				row.Issue = ExitIssueRouteUnavailable
			} else if _, listenerErr := managedExitProxy(coreFile, group); listenerErr != nil {
				if errors.Is(listenerErr, ErrExitListener) {
					row.Issue = ExitIssueFixedListenerRequired
				} else {
					row.Issue = ExitIssueRouteUnavailable
				}
			} else {
				row.Nodes = []string{selector.Now}
			}
			rows = append(rows, row)
			continue
		}
		if !ok || selector.Type != "Selector" || selector.Now == "" {
			continue
		}
		row.Current = selector.Now
		_, hasStaticListener := localListenerURL(coreFile, group.Name)
		row.Nodes = observableMembers(selector, all, benchMembers, hasStaticListener)
		if !slices.Contains(row.Nodes, selector.Now) {
			continue
		}
		rows = append(rows, row)
	}

	dialers := make(map[string]bool)
	for _, item := range all {
		if item.Dialer != "" {
			dialers[item.Dialer] = true
		}
	}
	var ordinary []ExitTarget
	for name, selector := range all {
		if _, configured := managed[name]; configured || name == "GLOBAL" || name == r.Cfg.Mihomo.TestGroup || dialers[name] || selector.Type != "Selector" || selector.Now == "" {
			continue
		}
		_, hasStaticListener := localListenerURL(coreFile, name)
		nodes := observableMembers(selector, all, benchMembers, hasStaticListener)
		if !slices.Contains(nodes, selector.Now) {
			continue
		}
		ordinary = append(ordinary, ExitTarget{Group: name, Current: selector.Now, Nodes: nodes})
	}
	sort.Slice(ordinary, func(i, j int) bool { return ordinary[i].Group < ordinary[j].Group })
	return append(rows, ordinary...), nil
}

func observableMembers(selector model.Proxy, all map[string]model.Proxy, benchMembers map[string]bool, currentHasStaticListener bool) []string {
	var nodes []string
	for _, name := range selector.All {
		candidate, ok := all[name]
		if ok && physical(candidate) && candidate.Dialer == "" && (benchMembers[name] || currentHasStaticListener && name == selector.Now) {
			nodes = append(nodes, name)
		}
	}
	return nodes
}

// ObserveExit records the trace endpoint's view of a route's final public IP.
// A managed chain uses its fixed chain listener. An ordinary selector borrows
// the isolated benchmark selector and restores it before recording a result.
func (r *Runner) ObserveExit(ctx context.Context, groupName, requestedNode string) (observation history.ExitObservation, err error) {
	return r.observeExit(ctx, groupName, requestedNode, nil)
}

// ObserveCurrentExitRegions compares the trace and anonymous Google Terms
// observations on the route that is already selected by the operator.
func (r *Runner) ObserveCurrentExitRegions(ctx context.Context, groupName string) (history.ExitObservation, error) {
	observation, err := r.observeExit(ctx, groupName, "", probe.GoogleCountryChecked)
	if err == nil && observation.Google != nil {
		if group, ok := r.Managed(observation.Group); ok && group.GoogleCountry != "" {
			r.saveCountryWatch(ctx, group, observation.Node, observation.Chain, observation.Google, time.Time{})
			if observation.Google.Status == history.GoogleRegionObserved && observation.Google.Country != group.GoogleCountry {
				if e := r.Store.RequestCountryCheck(ctx, group.Name); e != nil {
					r.logWarn("request early country check failed", "group", group.Name, "error", e)
				}
			}
		}
	}
	return observation, err
}

type countryLookup func(context.Context, string, time.Duration, probe.RouteCheck) (string, int64, error)

func (r *Runner) observeExit(ctx context.Context, groupName, requestedNode string, google countryLookup) (observation history.ExitObservation, err error) {
	if google != nil && requestedNode != "" {
		return observation, fmt.Errorf("%w: Google country is available only for the current exit", ErrExitConfiguration)
	}
	if strings.TrimSpace(r.Cfg.Speed.TraceURL) == "" {
		return observation, errors.Join(ErrExitUnavailable, ErrExitConfiguration)
	}
	target, err := r.exitTarget(ctx, groupName)
	if err != nil {
		return observation, errors.Join(ErrExitUnavailable, err)
	}
	if target.Chain != "" {
		if target.Issue != "" {
			if target.Issue == ExitIssueFixedListenerRequired {
				return observation, errors.Join(ErrExitUnavailable, ErrExitConfiguration, ErrExitListener,
					errors.New("need a fixed loopback mixed/http listener bound to the configured chain"))
			}
			return observation, errors.Join(ErrExitUnavailable, ErrExitConfiguration,
				errors.New("configured chain route is not safely observable"))
		}
		if requestedNode != "" && requestedNode != target.Current {
			return observation, fmt.Errorf("%w: managed chain %s can observe only its current front %s", ErrExitUnavailable, model.QuoteName(target.Group), model.QuoteName(target.Current))
		}
		return r.observeManagedExit(ctx, target, google)
	}
	requireCurrent := requestedNode == "" || requestedNode == target.Current
	if requestedNode == "" {
		requestedNode = target.Current
	}
	if !slices.Contains(target.Nodes, requestedNode) {
		return observation, fmt.Errorf("%w: node %s is not a safely observable direct member of %s", ErrExitUnavailable, model.QuoteName(requestedNode), model.QuoteName(target.Group))
	}
	return r.observeOrdinaryExit(ctx, target, requestedNode, requireCurrent, google)
}

func (r *Runner) exitTarget(ctx context.Context, group string) (ExitTarget, error) {
	if group == "" {
		return ExitTarget{}, errors.New("exit group is missing")
	}
	targets, err := r.ExitTargets(ctx)
	if err != nil {
		return ExitTarget{}, err
	}
	for _, target := range targets {
		if target.Group == group {
			return target, nil
		}
	}
	return ExitTarget{}, fmt.Errorf("group %s has no safely observable public exit", model.QuoteName(group))
}

type routeInspector func(proxyURL string, hops ...string) (history.ExitObservation, error)

func (r *Runner) observeManagedExit(ctx context.Context, target ExitTarget, google countryLookup) (history.ExitObservation, error) {
	observation, err := r.readManagedExit(ctx, target, func(proxyURL string, hops ...string) (history.ExitObservation, error) {
		return r.inspectExit(ctx, target, target.Current, proxyURL, google, hops...)
	})
	if err != nil {
		return history.ExitObservation{}, err
	}
	if err := r.Store.RecordExit(ctx, observation); err != nil {
		return history.ExitObservation{}, errors.Join(ErrExitPersistence, err)
	}
	if _, err := r.Store.RecordSelection(ctx, observation.Group, observation.Node, observation.At, false); err != nil {
		return history.ExitObservation{}, fmt.Errorf("%w: %v", ErrExitPersistence, err)
	}
	return observation, nil
}

func (r *Runner) readManagedExit(ctx context.Context, target ExitTarget, inspect routeInspector) (history.ExitObservation, error) {
	group, ok := r.Managed(target.Group)
	if !ok || group.Chain != target.Chain {
		return history.ExitObservation{}, fmt.Errorf("%w: managed exit %s is no longer configured", ErrExitUnavailable, model.QuoteName(target.Group))
	}
	coreFile, err := config.ReadCoreFile(r.Cfg.Mihomo.ConfigPath)
	if err != nil {
		return history.ExitObservation{}, errors.Join(ErrExitUnavailable, ErrExitConfiguration, fmt.Errorf("read serving core routing metadata: %w", err))
	}
	proxyURL, err := managedExitProxy(coreFile, group)
	if err != nil {
		return history.ExitObservation{}, errors.Join(ErrExitUnavailable, ErrExitConfiguration, err)
	}
	before, err := r.Core.Proxy(ctx, group.Name)
	if err != nil {
		return history.ExitObservation{}, err
	}
	if before.Type != "Selector" || before.Now != target.Current {
		return history.ExitObservation{}, fmt.Errorf("%w: managed front changed before observation", ErrExitChanged)
	}
	chain, err := r.Core.Proxy(ctx, group.Chain)
	if err != nil {
		return history.ExitObservation{}, err
	}
	if !physical(chain) || chain.Dialer != group.Name {
		return history.ExitObservation{}, fmt.Errorf("%w: live chain %s no longer uses dialer %s", ErrExitUnavailable, model.QuoteName(group.Chain), model.QuoteName(group.Name))
	}
	front, err := r.Core.Proxy(ctx, before.Now)
	if err != nil || !physical(front) || front.Dialer != "" {
		return history.ExitObservation{}, errors.Join(ErrExitUnavailable, err)
	}
	observation, err := inspect(proxyURL, group.Chain)
	if err != nil {
		return history.ExitObservation{}, errors.Join(ErrExitUnavailable, err)
	}
	after, err := r.Core.Proxy(ctx, group.Name)
	if err != nil || after.Type != "Selector" || after.Now != before.Now {
		return history.ExitObservation{}, errors.Join(ErrExitChanged, err)
	}
	chainAfter, err := r.Core.Proxy(ctx, group.Chain)
	if err != nil || !physical(chainAfter) || chainAfter.Dialer != group.Name || chainAfter.Provider != chain.Provider || chainAfter.Type != chain.Type {
		return history.ExitObservation{}, errors.Join(ErrExitChanged, err)
	}
	frontAfter, err := r.Core.Proxy(ctx, after.Now)
	if err != nil || !physical(frontAfter) || frontAfter.Dialer != "" || frontAfter.Provider != front.Provider || frontAfter.Type != front.Type {
		return history.ExitObservation{}, errors.Join(ErrExitChanged, err)
	}
	return observation, nil
}

func managedExitProxy(coreFile *config.CoreFile, group config.Group) (string, error) {
	if err := coreFile.CheckManaged([]config.Group{group}); err != nil {
		return "", err
	}
	if group.GeoProxy != "" {
		return group.GeoProxy, nil
	}
	if proxyURL, found := localListenerURL(coreFile, group.Chain); found {
		return proxyURL, nil
	}
	return "", errors.Join(ErrExitListener,
		errors.New("need a fixed loopback mixed/http listener bound to the configured chain"))
}

func (r *Runner) observeOrdinaryExit(ctx context.Context, target ExitTarget, node string, requireCurrent bool, google countryLookup) (observation history.ExitObservation, err error) {
	observation, err = r.readDirectExit(ctx, target, node, requireCurrent, func(proxyURL string, hops ...string) (history.ExitObservation, error) {
		return r.inspectExit(ctx, target, node, proxyURL, google, hops...)
	})
	if err != nil {
		return history.ExitObservation{}, err
	}
	if err := r.recordOrdinaryExit(ctx, observation, node == target.Current); err != nil {
		return history.ExitObservation{}, errors.Join(ErrExitPersistence, err)
	}
	return observation, nil
}

// readDirectExit lends the isolated selector for one checked route. A
// candidate probe must never start a production selection tenure.
func (r *Runner) readDirectExit(ctx context.Context, target ExitTarget, node string, requireCurrent bool, inspect routeInspector) (observation history.ExitObservation, err error) {
	err = withSelectorLock(ctx, "measure", func() (resultErr error) {
		inventory, err := r.Core.Inventory(ctx)
		if err != nil {
			return err
		}
		selector, ok := inventory[target.Group]
		automatic := target.survey && selector.Type == "URLTest"
		if !ok || (selector.Type != "Selector" && !automatic) || !slices.Contains(selector.All, node) {
			return fmt.Errorf("live group %s no longer contains %s", model.QuoteName(target.Group), model.QuoteName(node))
		}
		candidate, ok := inventory[node]
		if !ok || !physical(candidate) || candidate.Dialer != "" {
			return fmt.Errorf("node %s is not a direct physical proxy", model.QuoteName(node))
		}
		observingCurrent := node == selector.Now
		if selector.Now != target.Current || requireCurrent && !observingCurrent {
			return fmt.Errorf("%w: ordinary selector changed before observation", ErrExitChanged)
		}

		coreFile, err := config.ReadCoreFile(r.Cfg.Mihomo.ConfigPath)
		if err != nil {
			return errors.Join(ErrExitConfiguration, fmt.Errorf("read serving core routing metadata: %w", err))
		}
		if proxyURL, found := localListenerURL(coreFile, target.Group); found && observingCurrent && !automatic && !target.benchOnly {
			observation, err = inspect(proxyURL, target.Group, node)
			if err != nil {
				return errors.Join(ErrExitUnavailable, err)
			}
			if err := r.verifyDirectExit(ctx, target.Group, selector, candidate); err != nil {
				return err
			}
			return nil
		}

		if err := coreFile.CheckBench(r.Cfg.Mihomo); err != nil {
			return errors.Join(ErrExitConfiguration, err)
		}
		bench, ok := inventory[r.Cfg.Mihomo.TestGroup]
		if !ok || bench.Type != "Selector" || !slices.Contains(bench.All, node) {
			return fmt.Errorf("node %s is unavailable in isolated selector %s", model.QuoteName(node), model.QuoteName(r.Cfg.Mihomo.TestGroup))
		}
		if err := validateBenchIsolation(inventory, r.Cfg.Mihomo.TestGroup); err != nil {
			return err
		}
		original := bench.Now
		changed := original != node
		if changed {
			if original == "" || !slices.Contains(bench.All, original) {
				return fmt.Errorf("%w: isolated selector has no restorable original choice", ErrExitRestore)
			}
			defer func() {
				restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				current, readErr := r.Core.Proxy(restoreCtx, r.Cfg.Mihomo.TestGroup)
				switch {
				case readErr != nil:
					resultErr = errors.Join(resultErr, fmt.Errorf("%w: read isolated selector: %v", ErrExitRestore, readErr))
				case current.Now == original:
					// The mutation either failed before applying or was already restored.
				case current.Now != node:
					resultErr = errors.Join(resultErr, fmt.Errorf("%w: isolated selector changed externally; preserving the external choice", ErrExitRestore))
				default:
					if restoreErr := r.Core.Select(restoreCtx, r.Cfg.Mihomo.TestGroup, original); restoreErr != nil {
						resultErr = errors.Join(resultErr, fmt.Errorf("%w: %v", ErrExitRestore, restoreErr))
					} else if restored, e := r.Core.Proxy(restoreCtx, r.Cfg.Mihomo.TestGroup); e != nil || restored.Now != original {
						resultErr = errors.Join(resultErr, ErrExitRestore)
					}
				}
			}()
			if err := r.Core.Select(ctx, r.Cfg.Mihomo.TestGroup, node); err != nil {
				return err
			}
		}

		observation, err = inspect(r.Cfg.Mihomo.TestProxy, r.Cfg.Mihomo.TestGroup, node)
		if err != nil {
			return errors.Join(ErrExitUnavailable, err)
		}
		selected, err := r.Core.Proxy(ctx, r.Cfg.Mihomo.TestGroup)
		if err != nil || selected.Now != node {
			return errors.Join(ErrExitChanged, err)
		}
		return r.verifyDirectExit(ctx, target.Group, selector, candidate)
	})
	if err != nil {
		return history.ExitObservation{}, err
	}
	return observation, nil
}

func (r *Runner) verifyDirectExit(ctx context.Context, group string, original, before model.Proxy) error {
	inventory, err := r.Core.Inventory(ctx)
	if err != nil {
		return errors.Join(ErrExitChanged, err)
	}
	selector, member := inventory[group], inventory[before.Name]
	if selector.Type != original.Type || selector.Now != original.Now || !slices.Contains(selector.All, before.Name) ||
		!physical(member) || member.Dialer != "" || member.Type != before.Type || member.Provider != before.Provider {
		return ErrExitChanged
	}
	return nil
}

func (r *Runner) inspectExit(ctx context.Context, target ExitTarget, node, proxyURL string, google countryLookup, hops ...string) (history.ExitObservation, error) {
	if google != nil && node != target.Current {
		return history.ExitObservation{}, ErrExitChanged
	}
	trace, err := r.observeTrace(ctx, proxyURL, google != nil, hops...)
	if err != nil {
		return history.ExitObservation{}, err
	}
	observation := exitObservation(target.Group, target.Chain, node, trace)
	if google == nil {
		return observation, nil
	}
	observation.Google, err = r.queryGoogleRegion(ctx, proxyURL, google, func(ctx context.Context, conn net.Conn) error {
		return r.Core.VerifyExactRoute(ctx, conn, hops...)
	})
	return observation, err
}

func (r *Runner) queryGoogleRegion(ctx context.Context, proxyURL string, lookup countryLookup, check probe.RouteCheck) (*history.GoogleRegionObservation, error) {
	region := history.GoogleRegionObservation{Status: history.GoogleRegionUnknown}
	reservation, err := r.Store.Reserve(ctx, probe.GoogleCountryReadLimit, r.Cfg.Speed.ReservationLimit())
	if err != nil {
		if errors.Is(err, history.ErrBudget) {
			region.At, region.Reason = time.Now().UTC(), "budget"
			return &region, nil
		}
		return nil, errors.Join(ErrExitPersistence, err)
	}
	var used int64
	if reservation.Bytes < probe.GoogleCountryReadLimit {
		region.Reason = "budget"
	} else {
		timeout := min(positiveDuration(r.Cfg.Speed.Timeout, 5*time.Second), 5*time.Second)
		var country string
		country, used, err = lookup(ctx, proxyURL, timeout, check)
		if err != nil {
			region.Reason = probe.GoogleCountryFailure(err)
		} else {
			region.Country, region.Status = country, history.GoogleRegionObserved
		}
	}
	region.At = time.Now().UTC()
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := r.Store.Discard(settleCtx, reservation, used); err != nil {
		return nil, errors.Join(ErrExitPersistence, err)
	}
	return &region, ctx.Err()
}

func (r *Runner) observeTrace(ctx context.Context, proxyURL string, exact bool, hops ...string) (probe.ExitResult, error) {
	if strings.TrimSpace(r.Cfg.Speed.TraceURL) == "" {
		return probe.ExitResult{}, ErrExitConfiguration
	}
	var result probe.ExitResult
	var err error
	var entryIP string
	check := func(ctx context.Context, conn net.Conn) error {
		proof, err := r.Core.VerifiedTunnel(ctx, conn, exact, hops...)
		entryIP = proof.EntryIP
		return err
	}
	if r.exitCheck != nil {
		result, err = r.exitCheck(ctx, proxyURL, r.Cfg.Speed.TraceURL, r.Cfg.Speed.Timeout, check)
	} else {
		result, err = probe.ExitChecked(ctx, proxyURL, r.Cfg.Speed.TraceURL, r.Cfg.Speed.Timeout, check)
	}
	if errors.Is(err, probe.ErrNoPublicExit) {
		return probe.ExitResult{}, errors.Join(ErrExitNoPublicIP, err)
	}
	result.EntryIP = entryIP
	return result, err
}

func (r *Runner) recordOrdinaryExit(ctx context.Context, observation history.ExitObservation, current bool) error {
	if err := r.Store.RecordExit(ctx, observation); err != nil {
		return err
	}
	if current {
		_, err := r.Store.RecordSelection(ctx, observation.Group, observation.Node, observation.At, false)
		return err
	}
	return nil
}

func exitObservation(group, chain, node string, result probe.ExitResult) history.ExitObservation {
	if chain != "" {
		result.EntryIP = ""
	}
	return history.ExitObservation{
		Group: group, Chain: chain, Node: node, At: time.Now().UTC(),
		EntryIP: result.EntryIP,
		IP:      result.IP, Country: result.Country, Colo: result.Colo, Warp: result.Warp,
	}
}

func validateBenchIsolation(all map[string]model.Proxy, benchName string) error {
	for name, candidate := range all {
		usesBench := slices.Contains(candidate.All, benchName)
		if name == "GLOBAL" {
			usesBench = candidate.Now == benchName
		}
		if candidate.Dialer == benchName || name != benchName && usesBench {
			return fmt.Errorf("live %s consumes dedicated bench selector %s", model.QuoteName(name), model.QuoteName(benchName))
		}
	}
	return nil
}

func localListenerURL(core *config.CoreFile, target string) (string, bool) {
	for _, listener := range core.Listeners {
		if listener.Proxy != target || listener.Port == "" {
			continue
		}
		host := listener.Listen
		parsed := net.ParseIP(host)
		if host == "localhost" {
			host = "127.0.0.1"
		} else if parsed == nil || !parsed.IsLoopback() {
			continue
		}
		scheme := ""
		switch strings.ToLower(listener.Type) {
		case "mixed", "http":
			scheme = "http"
		case "socks", "socks5":
			scheme = "socks5"
		default:
			continue
		}
		return (&url.URL{Scheme: scheme, Host: net.JoinHostPort(host, listener.Port)}).String(), true
	}
	return "", false
}

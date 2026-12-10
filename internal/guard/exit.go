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
	Group   string
	Chain   string
	Current string
	Nodes   []string
	Managed bool
	Issue   string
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
		return r.observeManagedExit(ctx, target)
	}
	requireCurrent := requestedNode == "" || requestedNode == target.Current
	if requestedNode == "" {
		requestedNode = target.Current
	}
	if !slices.Contains(target.Nodes, requestedNode) {
		return observation, fmt.Errorf("%w: node %s is not a safely observable direct member of %s", ErrExitUnavailable, model.QuoteName(requestedNode), model.QuoteName(target.Group))
	}
	return r.observeOrdinaryExit(ctx, target, requestedNode, requireCurrent)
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

func (r *Runner) observeManagedExit(ctx context.Context, target ExitTarget) (history.ExitObservation, error) {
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
	result, err := r.observeTrace(ctx, proxyURL, r.route(group.Chain))
	if err != nil {
		return history.ExitObservation{}, errors.Join(ErrExitUnavailable, err)
	}
	after, err := r.Core.Proxy(ctx, group.Name)
	if err != nil || after.Type != "Selector" || after.Now != before.Now {
		return history.ExitObservation{}, errors.Join(ErrExitChanged, err)
	}
	chainAfter, err := r.Core.Proxy(ctx, group.Chain)
	if err != nil || !physical(chainAfter) || chainAfter.Dialer != group.Name {
		return history.ExitObservation{}, errors.Join(ErrExitChanged, err)
	}
	frontAfter, err := r.Core.Proxy(ctx, after.Now)
	if err != nil || !physical(frontAfter) || frontAfter.Dialer != "" {
		return history.ExitObservation{}, errors.Join(ErrExitChanged, err)
	}
	observation := exitObservation(target.Group, target.Chain, target.Current, result)
	if err := r.Store.RecordExit(ctx, observation); err != nil {
		return history.ExitObservation{}, fmt.Errorf("%w: %v", ErrExitPersistence, err)
	}
	if _, err := r.Store.RecordSelection(ctx, observation.Group, observation.Node, observation.At, false); err != nil {
		return history.ExitObservation{}, fmt.Errorf("%w: %v", ErrExitPersistence, err)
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

func (r *Runner) observeOrdinaryExit(ctx context.Context, target ExitTarget, node string, requireCurrent bool) (observation history.ExitObservation, err error) {
	recordCurrent := false
	err = withSelectorLock(ctx, "measure", func() (resultErr error) {
		inventory, err := r.Core.Inventory(ctx)
		if err != nil {
			return err
		}
		selector, ok := inventory[target.Group]
		if !ok || selector.Type != "Selector" || !slices.Contains(selector.All, node) {
			return fmt.Errorf("live group %s no longer contains %s", model.QuoteName(target.Group), model.QuoteName(node))
		}
		candidate, ok := inventory[node]
		if !ok || !physical(candidate) || candidate.Dialer != "" {
			return fmt.Errorf("node %s is not a direct physical proxy", model.QuoteName(node))
		}
		observingCurrent := node == selector.Now
		if requireCurrent && !observingCurrent {
			return fmt.Errorf("%w: ordinary selector changed before observation", ErrExitChanged)
		}

		coreFile, err := config.ReadCoreFile(r.Cfg.Mihomo.ConfigPath)
		if err != nil {
			return errors.Join(ErrExitConfiguration, fmt.Errorf("read serving core routing metadata: %w", err))
		}
		if proxyURL, found := localListenerURL(coreFile, target.Group); found && observingCurrent {
			result, err := r.observeTrace(ctx, proxyURL, r.route(target.Group, node))
			if err != nil {
				return errors.Join(ErrExitUnavailable, err)
			}
			current, err := r.Core.Proxy(ctx, target.Group)
			if err != nil || current.Now != node {
				return errors.Join(ErrExitChanged, err)
			}
			observation = exitObservation(target.Group, "", node, result)
			recordCurrent = true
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
					}
				}
			}()
			if err := r.Core.Select(ctx, r.Cfg.Mihomo.TestGroup, node); err != nil {
				return err
			}
		}

		result, err := r.observeTrace(ctx, r.Cfg.Mihomo.TestProxy, r.route(r.Cfg.Mihomo.TestGroup, node))
		if err != nil {
			return errors.Join(ErrExitUnavailable, err)
		}
		selected, err := r.Core.Proxy(ctx, r.Cfg.Mihomo.TestGroup)
		if err != nil || selected.Now != node {
			return errors.Join(ErrExitChanged, err)
		}
		if observingCurrent {
			current, err := r.Core.Proxy(ctx, target.Group)
			if err != nil || current.Now != node {
				return errors.Join(ErrExitChanged, err)
			}
			recordCurrent = true
		}
		observation = exitObservation(target.Group, "", node, result)
		return nil
	})
	if err != nil {
		return history.ExitObservation{}, err
	}
	if err := r.recordOrdinaryExit(ctx, observation, recordCurrent); err != nil {
		return history.ExitObservation{}, fmt.Errorf("%w: %v", ErrExitPersistence, err)
	}
	return observation, nil
}

func (r *Runner) observeTrace(ctx context.Context, proxyURL string, check probe.RouteCheck) (probe.ExitResult, error) {
	if strings.TrimSpace(r.Cfg.Speed.TraceURL) == "" {
		return probe.ExitResult{}, ErrExitConfiguration
	}
	var result probe.ExitResult
	var err error
	if r.exitCheck != nil {
		result, err = r.exitCheck(ctx, proxyURL, r.Cfg.Speed.TraceURL, r.Cfg.Speed.Timeout, check)
	} else {
		result, err = probe.ExitChecked(ctx, proxyURL, r.Cfg.Speed.TraceURL, r.Cfg.Speed.Timeout, check)
	}
	if errors.Is(err, probe.ErrNoPublicExit) {
		return probe.ExitResult{}, errors.Join(ErrExitNoPublicIP, err)
	}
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
	return history.ExitObservation{
		Group: group, Chain: chain, Node: node, At: time.Now().UTC(),
		IP: result.IP, Country: result.Country, Colo: result.Colo, Warp: result.Warp,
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

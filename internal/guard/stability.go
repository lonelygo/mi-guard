package guard

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

// IdleGrant is the maximum metered transfer per isolated socket.
const IdleGrant = 128 << 10

type idleStream interface {
	Run(context.Context) probe.IdleResult
	Close() error
}

type idleOpener func(context.Context, string, string, probe.IdleOptions, probe.RouteCheck) (idleStream, error)

// StabilitySweep never invokes a production selection. Even the current node
// is verified on the isolated listener. These events cannot affect ranking.
func (r *Runner) StabilitySweep(ctx context.Context, name, node string, ping time.Duration) ([]history.StabilityEvent, error) {
	return r.stabilitySweep(ctx, name, node, ping, func(ctx context.Context, proxy, target string, o probe.IdleOptions, check probe.RouteCheck) (idleStream, error) {
		t, err := probe.OpenIdle(ctx, proxy, target, o, check)
		if err != nil {
			return nil, err
		}
		return t, nil
	})
}

func (r *Runner) stabilitySweep(ctx context.Context, name, node string, ping time.Duration, open idleOpener) ([]history.StabilityEvent, error) {
	settings := r.Cfg.LongConnection
	if _, ok := r.Managed(name); !ok || name == r.Cfg.Mihomo.TestGroup {
		return nil, errors.New("长连接测试需要指定纳管主组")
	}
	if ping != 0 && (ping < time.Second || ping >= settings.Idle) {
		return nil, errors.New("PING 间隔应至少 1 秒且小于探测时长")
	}
	nodes, err := r.ProbeCandidates(ctx, name)
	if err != nil {
		return nil, err
	}
	if node != "" {
		if !slices.Contains(nodes, node) {
			return nil, errors.New("节点不在该组的隔离探测列表")
		}
		nodes = []string{node}
	}
	inventory, err := r.Core.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	target := ExitTarget{Group: name, Current: inventory[name].Now, benchOnly: true}
	opts := probe.IdleOptions{Idle: settings.Idle, Timeout: settings.Timeout, PingInterval: ping, MaxBytes: IdleGrant}
	// Limit concurrently open sockets. Do not queue a backlog of selector
	// changes while another test, a manual operation or recovery is running.
	handles := make(chan struct{}, 8)
	var wg sync.WaitGroup
	total := len(nodes) * len(settings.Targets)
	rows := make([]history.StabilityEvent, total)
	errs := make([]error, total)
	sweepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
outer:
	for index := 0; index < total; index++ {
		select {
		case handles <- struct{}{}:
		case <-sweepCtx.Done():
			break outer
		}
		n, origin := nodes[index/len(settings.Targets)], settings.Targets[index%len(settings.Targets)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-handles }()
			if sweepCtx.Err() != nil {
				return
			}
			e, err := r.probeStability(sweepCtx, target, inventory[n], origin, opts, open)
			rows[index] = e
			if err != nil {
				errs[index] = fmt.Errorf("%s: %w", model.QuoteName(n), err)
				if errors.Is(err, ErrExitRestore) || errors.Is(err, ErrExitChanged) || errors.Is(err, ErrExitConfiguration) {
					cancel()
				}
			}
		}()
	}
	wg.Wait()
	rows = slices.DeleteFunc(rows, func(e history.StabilityEvent) bool { return e.At.IsZero() })
	return rows, errors.Join(ctx.Err(), errors.Join(errs...))
}

func (r *Runner) probeStability(ctx context.Context, target ExitTarget, node model.Proxy, origin string, opts probe.IdleOptions, open idleOpener) (event history.StabilityEvent, err error) {
	res, err := r.Store.Reserve(ctx, IdleGrant, r.Cfg.Speed.ReservationLimit())
	if err != nil {
		return event, err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err = errors.Join(err, r.Store.Discard(closeCtx, res, event.Bytes))
	}()
	if res.Bytes < IdleGrant {
		return event, history.ErrBudget
	}
	var t idleStream
	_, err = r.readDirectExit(ctx, target, node.Name, false, func(proxy string, hops ...string) (history.ExitObservation, error) {
		var openErr error
		t, openErr = open(ctx, proxy, origin, opts, r.route(hops...))
		return history.ExitObservation{}, openErr
	})
	if t != nil {
		defer t.Close()
	}
	if err != nil {
		return event, err
	}
	// readDirectExit has now restored the previous bench choice and released
	// the measurement lock. TLS, HTTP/2 and the entire idle wait stay on t.
	u, _ := url.Parse(origin)
	event = history.StabilityEvent{
		At: time.Now().UTC(), Kind: history.StabilityIdle, Group: target.Group, Node: node.Name, Protocol: node.Type,
		RequestedMS: opts.Idle.Milliseconds(), PingMS: opts.PingInterval.Milliseconds(), Target: u.Host,
	}
	if opts.PingInterval > 0 {
		event.Kind = history.StabilityPing
	}
	result := t.Run(ctx)
	event.End = time.Now().UTC()
	event.IdleMS, event.Bytes, event.Outcome = result.IdleElapsed.Milliseconds(), result.Bytes, result.Outcome
	if ctx.Err() != nil || result.Outcome == "canceled" {
		return event, ctx.Err()
	}
	if exits, readErr := r.Store.LatestExits(ctx); readErr == nil {
		attachRecentIP(&event, exits)
	}
	return event, r.Store.RecordStability(ctx, event)
}

func attachRecentIP(e *history.StabilityEvent, exits []history.ExitObservation) {
	for _, o := range exits {
		if o.Group == e.Group && o.Node == e.Node && o.Chain == "" && o.IP != "" && !o.At.After(e.At) && e.At.Sub(o.At) <= history.StabilityIPMaxAge && (e.TraceAt == nil || o.At.After(*e.TraceAt)) {
			e.IP, e.TraceAt = o.IP, &o.At
		}
	}
}

func (d *daemonRuntime) stabilityLoop(ctx context.Context) {
	defer d.wg.Done()
	r := d.runner
	cfg := r.Cfg.LongConnection
	// A service restart must not trigger a new full sweep every time.
	jobs, _ := r.Store.JobStatuses()
	for ctx.Err() == nil {
		var due time.Time
		var next config.Group
		for _, g := range r.Cfg.Groups {
			if !cfg.Scheduled(g.Name) {
				continue
			}
			key := history.JobStatus{Kind: "stability", Group: g.Name}.Key()
			last := jobs[key].At
			if jobs[key].State == "running" {
				last = time.Time{}
			}
			when := last.Add(cfg.Interval)
			if last.IsZero() {
				when = time.Time{}
			}
			if next.Name == "" || when.Before(due) {
				next, due = g, when
			}
		}
		if next.Name == "" {
			return
		}
		if delay := time.Until(due); delay > 0 && !waitContext(ctx, delay) {
			return
		}
		r.recordJob(ctx, history.JobStatus{Kind: "stability", Group: next.Name, State: "running"})
		rows, err := r.StabilitySweep(ctx, next.Name, "", cfg.PingInterval)
		if ctx.Err() != nil {
			return
		}
		good := 0
		for _, e := range rows {
			if e.Outcome == "ok" {
				good++
			}
		}
		j := history.JobStatus{At: time.Now().UTC(), Group: next.Name, Kind: "stability", State: "ok", Count: good, Total: len(rows)}
		j.Next = j.At.Add(cfg.Interval)
		if err != nil {
			r.logWarn("long connection sweep incomplete", "group", next.Name, "error", err)
		}
		switch {
		case errors.Is(err, history.ErrBudget):
			j.State = "budget"
		case good == 0:
			j.State = "failed"
		case err != nil || good != len(rows):
			j.State = "partial"
		}
		if jobs == nil {
			jobs = map[string]history.JobStatus{}
		}
		jobs[j.Key()] = j
		r.recordJob(ctx, j)
	}
}

package guard

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/policy"
)

var errAffinityChanged = errors.New("egress preference changed before selection")

// Keep the original ranking intact. Only advance candidates inside its
// bandwidth tier, and never create a new selection or a country permit here.
type affinityPlan struct {
	reference history.ExitObservation
	preferred []model.Sample
	detail    string
}

func (p affinityPlan) same(ip string) bool { return p.reference.IP != "" && ip == p.reference.IP }

func (p affinityPlan) reason(matched bool) string {
	if matched {
		return "出口亲和 · 同档优先使用同 IP 线路"
	}
	return p.detail
}

// A reference selector is read-only. A concurrent manual change or a newer
// observation must invalidate the preference before the production write.
func (r *Runner) affinityStillMatches(ctx context.Context, p affinityPlan, candidate history.ExitObservation) bool {
	ref := p.reference
	if !p.same(candidate.IP) || !r.recentIP(ref, time.Now()) || !r.recentIP(candidate, time.Now()) {
		return false
	}
	live, err := r.Core.Proxy(ctx, ref.Group)
	if err != nil || live.Type != "Selector" || live.Now != ref.Node || !slices.Contains(live.All, ref.Node) {
		return false
	}
	rows, err := r.Store.LatestExits(ctx)
	if err != nil {
		return false
	}
	var anchorOK, candidateOK bool
	now := time.Now()
	for _, row := range rows {
		if !p.same(row.IP) || !r.recentIP(row, now) {
			continue
		}
		if row.Group == ref.Group && row.Node == ref.Node {
			anchorOK = true
		}
		if row.Group == candidate.Group && row.Node == candidate.Node {
			candidateOK = true
		}
	}
	return anchorOK && candidateOK
}

func (r *Runner) recentIP(row history.ExitObservation, now time.Time) bool {
	ip, ok := model.CanonicalPublicIP(row.IP)
	return ok && ip == row.IP && row.Chain == "" && !row.At.After(now) && now.Sub(row.At) <= r.Cfg.Selection.IPAffinityMaxAge
}

// A missing candidate reading can be filled during a performance decision.
// The observer only borrows the isolated selector and never commits a node.
func (r *Runner) affinityTrace(ctx context.Context, group, original, node string) (history.ExitObservation, error) {
	target := ExitTarget{Group: group, Current: original, benchOnly: true}
	timed, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	row, err := r.readDirectExit(timed, target, node, node == original, func(proxy string, hops ...string) (history.ExitObservation, error) {
		check := func(ctx context.Context, c net.Conn) error { return r.Core.VerifyExactRoute(ctx, c, hops...) }
		result, e := r.observeTrace(timed, proxy, check)
		if e != nil {
			return history.ExitObservation{}, e
		}
		return exitObservation(group, "", node, result), nil
	})
	if errors.Is(err, ErrExitRestore) || errors.Is(err, ErrExitChanged) {
		return history.ExitObservation{}, err
	}
	if err != nil || !r.recentIP(row, time.Now()) {
		return history.ExitObservation{}, nil
	}
	if e := r.Store.RecordExitFrom(timed, row, history.ScoreCandidate); e != nil {
		return history.ExitObservation{}, nil
	}
	return row, nil
}

func (r *Runner) planAffinity(ctx context.Context, g config.Group, current model.Proxy, ranked []model.Sample, decision *history.Decision) (affinityPlan, error) {
	var p affinityPlan
	anchor := g.AffinityGroup()
	if anchor == "" || g.Mode != config.GroupModeSelector || r.Store == nil || decision == nil || decision.Trigger == "manualSelect" || len(ranked) < 2 || ranked[0].Node == current.Now {
		return p, nil
	}
	threshold, known := policy.PreferredThreshold(ranked, r.Cfg.Selection.NearBestPct)
	if !known {
		return p, nil
	}
	// A persistent slowdown may put a healthy, faster incumbent behind a
	// weaker alternative in the same band. IP affinity must not demote it.
	incumbent, measured := sampleFor(current.Now, ranked)
	tier := slices.DeleteFunc(slices.Clone(ranked), func(s model.Sample) bool {
		if decision.Trigger == "slowConfirmation" && measured && s.Node != current.Now && s.Mbps <= incumbent.Mbps {
			return true
		}
		return !policy.HasBandwidth(s) || s.Mbps < threshold || s.Mbps < g.MinMbps || g.Excluded(s.Node) || !slices.Contains(current.All, s.Node)
	})
	if len(tier) < 2 {
		return p, nil
	}
	p.detail = "出口亲和 · 参考地址未确认，按原顺序验证"
	ref := current
	if anchor != g.Name {
		var err error
		ref, err = r.Core.Proxy(ctx, anchor)
		if err != nil || ref.Type != "Selector" || ref.Now == "" || !slices.Contains(ref.All, ref.Now) {
			return p, nil
		}
	}
	// A failed primary needs prompt recovery. Use only recent evidence to
	// shortlist peers here. Normal protected commits still verify the candidate.
	emergency := decision.Trigger == "hardFailure" || decision.Trigger == "countryRecovery"
	rows, err := r.Store.LatestExits(ctx)
	if err != nil {
		return p, nil
	}
	recent := make(map[[2]string]history.ExitObservation)
	now := time.Now()
	for _, row := range rows {
		if (row.Group == g.Name || row.Group == anchor) && r.recentIP(row, now) {
			recent[[2]string{row.Group, row.Node}] = row
		}
	}
	search, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	p.reference = recent[[2]string{anchor, ref.Now}]
	if p.reference.IP == "" && !emergency {
		if p.reference, err = r.affinityTrace(search, anchor, ref.Now, ref.Now); err != nil {
			return p, err
		}
	}
	if p.reference.IP == "" {
		return p, nil
	}
	p.detail = "出口亲和 · 同档无可确认的同 IP 线路，按原顺序验证"
	for _, s := range tier {
		row := recent[[2]string{g.Name, s.Node}]
		if s.Node == ref.Now {
			row = p.reference
		}
		if row.IP == "" && !emergency && search.Err() == nil {
			if row, err = r.affinityTrace(search, g.Name, current.Now, s.Node); err != nil {
				return p, err
			}
		}
		if p.same(row.IP) {
			p.preferred = append(p.preferred, s)
		}
	}
	return p, nil
}

package guard

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
	"github.com/lonelygo/mi-guard/internal/probe"
)

var ErrCountryBlocked = errors.New("no eligible route with a confirmed Google country")

type countryPermit struct {
	member model.Proxy
	google *history.GoogleRegionObservation
}

// A slow public-page request must not hold the global production write lock.
// Serialize CLI, map and daemon work for this selector across processes.
func withSelectionLock(ctx context.Context, group config.Group, fn func() error) error {
	if group.GoogleCountry == "" {
		return withSelectorLock(ctx, "apply", fn)
	}
	return withSelectorLock(ctx, fmt.Sprintf("country-%x", sha256.Sum256([]byte(group.Name))), fn)
}

func countryPermits(proof *history.GoogleRegionObservation, required string, now time.Time) bool {
	return proof != nil && required != "" && proof.Status == history.GoogleRegionObserved &&
		proof.Country == required && !proof.At.After(now) && now.Sub(proof.At) <= 30*time.Second
}

func (r *Runner) validateCountryTarget(ctx context.Context, group config.Group, current, candidate model.Proxy) error {
	inventory, err := r.Core.Inventory(ctx)
	if err != nil {
		return err
	}
	live, member := inventory[group.Name], inventory[candidate.Name]
	if live.Now != current.Now {
		return ErrManualOverride
	}
	if live.Type != "Selector" || !slices.Equal(live.All, current.All) ||
		!slices.Contains(live.All, candidate.Name) || !physical(member) || member.Dialer != "" ||
		member.Name != candidate.Name || member.Type != candidate.Type || member.Provider != candidate.Provider {
		return ErrExitChanged
	}
	return r.validateLiveDialer(ctx, group)
}

func unknownCountry(reason string) *history.GoogleRegionObservation {
	return &history.GoogleRegionObservation{At: time.Now().UTC(), Status: history.GoogleRegionUnknown, Reason: reason}
}

// A front is inspected through the isolated physical member, never through
// the production chain listener. Its identity does not include the chain.
func (r *Runner) candidateCountry(ctx context.Context, group config.Group, current, member model.Proxy, sample model.Sample, event *history.Decision) (history.ExitObservation, error) {
	if member.Name != sample.Node || member.Dialer != "" || (sample.Provider != "" || sample.ProxyType != "") && sample.Provider != member.Provider ||
		sample.ProxyType != "" && sample.ProxyType != member.Type {
		return history.ExitObservation{}, ErrExitChanged
	}
	observation, err := r.inspectCountry(ctx, group, current.Now, member.Name, false, history.ScoreCandidate)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrExitRestore) || errors.Is(err, ErrExitChanged) ||
			errors.Is(err, ErrExitPersistence) || errors.Is(err, ErrExitConfiguration) {
			return history.ExitObservation{}, err
		}
		r.logWarn("candidate route could not be proved", "group", group.Name, "node", member.Name, "error", err)
		observation.Google = unknownCountry("route")
	}
	if i := decisionCandidateIndex(event.Candidates, safeDecisionLabel(member.Name), true); i >= 0 {
		event.Candidates[i].Google = observation.Google
	}
	return observation, nil
}

// Google is the sole source of country eligibility. Trace enriches the
// observation with the public IP only when that separate request succeeds.
func (r *Runner) observeCountry(ctx context.Context, group config.Group, current, node string, final bool) (history.ExitObservation, error) {
	return r.inspectCountry(ctx, group, current, node, final, history.ScoreCurrent)
}

func (r *Runner) inspectCountry(ctx context.Context, group config.Group, current, node string, final bool, source string) (history.ExitObservation, error) {
	target := ExitTarget{Group: group.Name, Current: current, survey: source == history.ScoreSurvey}
	if final {
		if group.Chain == "" || node != current {
			return history.ExitObservation{}, ErrExitConfiguration
		}
		target.Chain = group.Chain
	}
	if time.Now().UnixNano() < r.countryResume.Load() {
		return history.ExitObservation{Google: unknownCountry("rate_limited")}, nil
	}
	inspect := func(proxyURL string, hops ...string) (history.ExitObservation, error) {
		if time.Now().UnixNano() < r.countryResume.Load() {
			return history.ExitObservation{Google: unknownCountry("rate_limited")}, nil
		}
		check := func(ctx context.Context, connection net.Conn) error {
			return r.Core.VerifyExactRoute(ctx, connection, hops...)
		}
		lookup := r.countryCheck
		if lookup == nil {
			lookup = probe.GoogleCountryChecked
		}
		observation := history.ExitObservation{Group: group.Name, Chain: target.Chain, Node: node, At: time.Now().UTC()}
		if r.Cfg.Speed.TraceURL != "" {
			traceCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			trace, traceErr := r.observeTrace(traceCtx, proxyURL, true, hops...)
			cancel()
			if traceErr == nil {
				observation = exitObservation(group.Name, target.Chain, node, trace)
			} else {
				r.logWarn("optional exit IP observation unavailable", "group", group.Name, "node", node, "error", traceErr)
			}
		}
		google, err := r.queryGoogleRegion(ctx, proxyURL, lookup, check)
		if google != nil && google.Reason == "rate_limited" {
			r.countryResume.Store(time.Now().Add(r.Cfg.Schedule.GoogleInterval).UnixNano())
		}
		observation.Google = google
		return observation, err
	}
	var observation history.ExitObservation
	var err error
	if final {
		observation, err = r.readManagedExit(ctx, target, inspect)
	} else {
		observation, err = r.readDirectExit(ctx, target, node, node == current, inspect)
	}
	if err != nil {
		return history.ExitObservation{}, err
	}
	if observation.IP != "" {
		if err := r.Store.RecordExitFrom(ctx, observation, source); err != nil {
			if errors.Is(err, history.ErrGoogleRegionSuperseded) {
				return history.ExitObservation{}, ErrExitChanged
			}
			if source == history.ScoreSurvey {
				return history.ExitObservation{}, errors.Join(ErrExitPersistence, err)
			}
			r.logWarn("record country and IP observation failed", "group", group.Name, "node", node, "error", err)
		}
	} else if observation.Google != nil {
		if err := r.Store.RecordRegionOnly(ctx, group.Name, target.Chain, node, source, *observation.Google); err != nil {
			if source == history.ScoreSurvey {
				return history.ExitObservation{}, errors.Join(ErrExitPersistence, err)
			}
			r.logWarn("record country without IP failed", "group", group.Name, "error", err)
		}
	}
	return observation, nil
}

type countryCounts struct {
	wrong, unknown, other, passed int
	countries                     map[string]int
}

func countCountries(event history.Decision) countryCounts {
	counts := countryCounts{countries: make(map[string]int)}
	if g := event.CurrentGoogle; g != nil && g.Status == history.GoogleRegionObserved && g.Country != event.ExpectedCountry {
		// A recovery ranking deliberately omits the incumbent.
		counts.wrong++
		counts.countries[g.Country]++
	}
	for _, item := range event.Candidates {
		if item.Rank == 0 && item.ValidationOrder == 0 {
			continue
		}
		switch item.Validation {
		case "countryMismatch":
			counts.wrong++
			if item.Google != nil {
				counts.countries[item.Google.Country]++
			}
		case "countryUnknown", "notReached", "proxyReadFailed", "":
			counts.unknown++
		case "passed":
			counts.passed++
		default:
			counts.other++
		}
	}
	return counts
}

func countrySummary(event history.Decision) string {
	counts := countCountries(event)
	parts := []string{"Google 地区校验未通过，预期 " + event.ExpectedCountry}
	if counts.wrong > 0 {
		total := counts.wrong + counts.unknown + counts.other + counts.passed
		parts = append(parts, fmt.Sprintf("本轮地区不符 %d/%d", counts.wrong, total))
		var countries []string
		for _, code := range slices.Sorted(maps.Keys(counts.countries)) {
			countries = append(countries, fmt.Sprintf("%s × %d", code, counts.countries[code]))
		}
		if len(countries) != 0 {
			parts = append(parts, strings.Join(countries, " · "))
		}
	}
	if counts.unknown > 0 {
		parts = append(parts, fmt.Sprintf("未确认 %d", counts.unknown))
	}
	if counts.other > 0 {
		parts = append(parts, fmt.Sprintf("其他淘汰 %d", counts.other))
	}
	return strings.Join(parts, "，") + "，保留原选择"
}

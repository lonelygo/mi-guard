package guard

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/model"
)

// ExitGroup describes the current physical inventory. Membership is
// independent of the set of selectors managed by the daemon.
type ExitGroup struct {
	Name        string   `json:"name"`
	Current     string   `json:"current"`
	Chain       string   `json:"chain,omitempty"`
	Expected    string   `json:"expected,omitempty"`
	Nodes       []string `json:"nodes"`
	SurveyCount int      `json:"surveyCount"`
}

func (r *Runner) ExitGroups(all map[string]model.Proxy) []ExitGroup {
	test := r.Cfg.Mihomo.TestGroup
	bench := all[test]
	available := map[string]bool{}
	if bench.Type == "Selector" && r.Cfg.Speed.TraceURL != "" && validateBenchIsolation(all, test) == nil {
		for _, node := range bench.All {
			available[node] = true
		}
	}
	dialers := map[string]bool{}
	for _, p := range all {
		if p.Dialer != "" {
			dialers[p.Dialer] = true
		}
	}
	var groups []ExitGroup
	for name, p := range all {
		if name == test || name == "GLOBAL" || p.Type != "Selector" && p.Type != "URLTest" || name == "" || strings.ContainsAny(name, "\x00\r\n") {
			continue
		}
		cfg, managed := r.Managed(name)
		if !managed && dialers[name] {
			continue
		}
		g := ExitGroup{Name: name, Current: p.Now, Chain: cfg.Chain, Expected: cfg.GoogleCountry}
		var excluded *regexp.Regexp
		if cfg.Exclude != "" {
			var err error
			excluded, err = regexp.Compile(cfg.Exclude)
			if err != nil {
				continue
			}
		}
		seen := map[string]bool{}
		for _, node := range p.All {
			leaf := all[node]
			if seen[node] || node == test || leaf.Name != node || !physical(leaf) || leaf.Dialer != "" || strings.ContainsAny(node, "\r\n\x00") {
				continue
			}
			seen[node] = true
			g.Nodes = append(g.Nodes, node)
			if available[node] && (excluded == nil || !excluded.MatchString(node)) {
				g.SurveyCount++
			}
		}
		if len(g.Nodes) == 0 {
			continue
		}
		// Mixed routing groups are not regional inventories. A member in one
		// of those groups must never make its nonphysical peers survey targets.
		if !managed && len(g.Nodes) != len(p.All) {
			continue
		}
		if !seen[p.Now] || g.Chain != "" || dialers[name] {
			g.SurveyCount = 0
		}
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b ExitGroup) int { return cmp.Compare(a.Name, b.Name) })
	return groups
}

// SurveyExitGroup performs a one-off survey, including ordinary URLTest
// groups. It never registers a country requirement or changes their choices.
func (r *Runner) SurveyExitGroup(ctx context.Context, name string) (SurveyResult, error) {
	all, err := r.Core.Inventory(ctx)
	if err != nil {
		return SurveyResult{}, err
	}
	for _, g := range r.ExitGroups(all) {
		if g.Name != name || g.SurveyCount == 0 {
			continue
		}
		group, ok := r.Managed(name)
		if !ok {
			group = config.Group{Name: name, Mode: config.GroupModeSelector}
		}
		members := all[r.Cfg.Mihomo.TestGroup].All
		nodes := slices.DeleteFunc(slices.Clone(g.Nodes), func(node string) bool { return !slices.Contains(members, node) })
		return r.surveyNodes(ctx, group, ExitTarget{Group: g.Name, Current: g.Current, Nodes: nodes})
	}
	return SurveyResult{}, ErrExitConfiguration
}

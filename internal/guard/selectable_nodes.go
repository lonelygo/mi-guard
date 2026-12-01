package guard

import (
	"context"
	"fmt"
	"regexp"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/model"
)

// SelectableNodes returns exact direct physical members that SelectNode may
// validate. It does not require membership in the dedicated benchmark group.
func (r *Runner) SelectableNodes(ctx context.Context, group config.Group) ([]string, error) {
	live, err := r.Core.Proxy(ctx, group.Name)
	if err != nil {
		return nil, err
	}
	if live.Type != "Selector" {
		return []string{}, nil
	}
	var exclude *regexp.Regexp
	if group.Exclude != "" {
		exclude, err = regexp.Compile(group.Exclude)
		if err != nil {
			return nil, fmt.Errorf("%s exclude_regex: %w", model.QuoteName(group.Name), err)
		}
	}
	nodes := make([]string, 0, len(live.All))
	for _, name := range live.All {
		if name == r.Cfg.Mihomo.TestGroup || exclude != nil && exclude.MatchString(name) {
			continue
		}
		candidate, readErr := r.Core.Proxy(ctx, name)
		if readErr != nil || !physical(candidate) || candidate.Dialer == r.Cfg.Mihomo.TestGroup {
			continue
		}
		nodes = append(nodes, name)
	}
	return nodes, nil
}

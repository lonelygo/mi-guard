package probe

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

// ExitResult is public source-address telemetry reported by the configured
// trace endpoint. Country and colo describe that endpoint's view of the IP.
type ExitResult struct {
	EntryIP string // set by the caller from the local tunnel, never from Trace text
	IP      string
	Country string
	Colo    string
	Warp    string
}

// ErrNoPublicExit means the configured trace endpoint did not report a
// canonical public source address. Callers can present this without exposing
// the endpoint or its response.
var ErrNoPublicExit = errors.New("trace did not report a public exit address")

// ExitChecked observes one verified proxy route without consulting a search
// or application service. The trace endpoint must return a public IP.
func ExitChecked(ctx context.Context, proxyURL, traceURL string, timeout time.Duration, check RouteCheck) (ExitResult, error) {
	if strings.TrimSpace(traceURL) == "" {
		return ExitResult{}, errors.New("exit trace URL is not configured")
	}
	requestContext := ctx
	cancel := func() {}
	if timeout > 0 {
		requestContext, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	trace, err := fetchText(requestContext, proxyURL, traceURL, check, true)
	if err != nil {
		return ExitResult{}, fmt.Errorf("exit trace probe: %w", err)
	}
	result := parseExitTrace(trace)
	canonicalIP, ok := model.CanonicalPublicIP(result.IP)
	if !ok {
		return ExitResult{}, fmt.Errorf("%w: %q", ErrNoPublicExit, result.IP)
	}
	result.IP = canonicalIP
	return result, nil
}

func parseExitTrace(trace string) ExitResult {
	var result ExitResult
	for _, line := range strings.Split(trace, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "ip":
			result.IP = value
		case "colo":
			if normalized, ok := model.NormalizeExitColo(value); ok {
				result.Colo = normalized
			}
		case "loc":
			if normalized, ok := model.NormalizeExitCountry(value); ok {
				result.Country = normalized
			}
		case "warp":
			if normalized, ok := model.NormalizeExitWarp(value); ok {
				result.Warp = normalized
			}
		}
	}
	return result
}

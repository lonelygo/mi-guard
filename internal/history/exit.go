package history

import (
	"errors"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

const exitObservationRetention = 2048

// ErrGoogleRegionSuperseded means the paired IP observation is no longer
// current or a more recent, different Google reading already took its place.
var ErrGoogleRegionSuperseded = errors.New("Google country reading was superseded")

const (
	GoogleRegionObserved = "observed"
	GoogleRegionUnknown  = "unknown"
)

// GoogleRegionObservation is an independent reading of Google's public
// Terms country version through the route in the containing exit record.
type GoogleRegionObservation struct {
	At      time.Time `json:"at"`
	Country string    `json:"country,omitempty"`
	Status  string    `json:"status"`
	Reason  string    `json:"reason,omitempty"`
}

// ExitObservation is one route-proven public egress observation. Group, Chain
// and Node form the exact route identity, so a later selection cannot inherit
// an address observed through another node or path.
type ExitObservation struct {
	EntryIP string                   `json:"-"` // same-tunnel evidence lives only in the score event
	At      time.Time                `json:"at"`
	Group   string                   `json:"group"`
	Chain   string                   `json:"chain"`
	Node    string                   `json:"node"`
	IP      string                   `json:"ip"`
	Country string                   `json:"country"`
	Colo    string                   `json:"colo"`
	Warp    string                   `json:"warp"`
	Google  *GoogleRegionObservation `json:"google,omitempty"`
}

func normalizeExitObservation(observation ExitObservation) (ExitObservation, error) {
	if observation.At.IsZero() {
		return ExitObservation{}, errors.New("exit observation time is missing")
	}
	var err error
	if observation.Group, err = exitIdentity(observation.Group, false); err != nil {
		return ExitObservation{}, errors.New("exit observation group is invalid")
	}
	if observation.Chain, err = exitIdentity(observation.Chain, true); err != nil {
		return ExitObservation{}, errors.New("exit observation chain is invalid")
	}
	if observation.Node, err = exitIdentity(observation.Node, false); err != nil {
		return ExitObservation{}, errors.New("exit observation node is invalid")
	}
	trimmedIP := strings.TrimSpace(observation.IP)
	canonicalIP, ok := model.CanonicalPublicIP(trimmedIP)
	if !ok || canonicalIP != trimmedIP {
		return ExitObservation{}, errors.New("exit observation needs a canonical public IP address")
	}
	observation.IP = canonicalIP
	if observation.Country, ok = model.NormalizeExitCountry(observation.Country); !ok {
		return ExitObservation{}, errors.New("exit observation country is invalid")
	}
	if observation.Colo, ok = model.NormalizeExitColo(observation.Colo); !ok {
		return ExitObservation{}, errors.New("exit observation colo is invalid")
	}
	if observation.Warp, ok = model.NormalizeExitWarp(observation.Warp); !ok {
		return ExitObservation{}, errors.New("exit observation WARP status is invalid")
	}
	observation.At = observation.At.UTC()
	if observation.Google != nil {
		google, err := normalizeGoogleRegionObservation(*observation.Google)
		if err != nil {
			return ExitObservation{}, err
		}
		observation.Google = &google
	}
	return observation, nil
}

func normalizeGoogleRegionObservation(google GoogleRegionObservation) (GoogleRegionObservation, error) {
	if google.At.IsZero() {
		return GoogleRegionObservation{}, errors.New("Google country observation time is missing")
	}
	country, ok := model.NormalizeExitCountry(google.Country)
	if !ok || (google.Status != GoogleRegionObserved && google.Status != GoogleRegionUnknown) ||
		(google.Status == GoogleRegionObserved) != (country != "") {
		return GoogleRegionObservation{}, errors.New("Google country observation status and country are invalid")
	}
	if google.Reason != "" && google.Status != GoogleRegionUnknown {
		return GoogleRegionObservation{}, errors.New("an observed Google country cannot have an unknown reason")
	}
	switch google.Reason {
	case "", "timeout", "route", "rate_limited", "http", "format", "network", "budget":
	default:
		return GoogleRegionObservation{}, errors.New("Google country observation reason is invalid")
	}
	google.At = google.At.UTC()
	google.Country = country
	return google, nil
}

func exitIdentity(value string, optional bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" && optional {
		return "", nil
	}
	if trimmed == "" || len(value) > 256 || strings.ContainsAny(value, "\r\n\x00") || strings.Contains(trimmed, "://") || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~/") {
		return "", errors.New("invalid route identity")
	}
	return value, nil
}

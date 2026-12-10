package history

import (
	"errors"
	"strings"
	"time"

	"github.com/lonelygo/mi-guard/internal/model"
)

const exitObservationRetention = 2048

// ExitObservation is one route-proven public egress observation. Group, Chain
// and Node form the exact route identity, so a later selection cannot inherit
// an address observed through another node or path.
type ExitObservation struct {
	At      time.Time `json:"at"`
	Group   string    `json:"group"`
	Chain   string    `json:"chain"`
	Node    string    `json:"node"`
	IP      string    `json:"ip"`
	Country string    `json:"country"`
	Colo    string    `json:"colo"`
	Warp    string    `json:"warp"`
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
	return observation, nil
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

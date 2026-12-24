package mihomo

import (
	"context"
	"net/http"
	"time"
)

// TrafficConnection projects only fields used by the local map and its
// foreground inspector and opt-in MATCH history.
type TrafficConnection struct {
	ID          string    `json:"id"`
	Start       time.Time `json:"start"`
	Chains      []string  `json:"chains"`
	Upload      int64     `json:"upload"`
	Download    int64     `json:"download"`
	Rule        string    `json:"rule"`
	RulePayload string    `json:"rulePayload"`
	Metadata    struct {
		Host            string    `json:"host"`
		Port            routePort `json:"destinationPort"`
		Network         string    `json:"network"`
		Inbound         string    `json:"type"`
		Process         string    `json:"process"`
		ProcessPath     string    `json:"processPath"`
		Destination     string    `json:"destinationIP"`
		TargetCountries []string  `json:"destinationGeoIP"`
		Peer            string    `json:"remoteDestination"`
	} `json:"metadata"`
}

type TrafficSnapshot struct {
	Connections []TrafficConnection `json:"connections"`
	Upload      *int64              `json:"uploadTotal"`
	Download    *int64              `json:"downloadTotal"`
}

func (c *Client) ActiveTraffic(ctx context.Context) (TrafficSnapshot, error) {
	var data TrafficSnapshot
	err := c.json(ctx, http.MethodGet, "/connections", nil, &data)
	return data, err
}

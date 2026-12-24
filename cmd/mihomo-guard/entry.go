package main

import (
	"slices"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/flight"
	"github.com/lonelygo/mi-guard/internal/history"
	"github.com/lonelygo/mi-guard/internal/model"
)

type entryLocation struct {
	IP      string `json:"ip"`
	Country string `json:"country,omitempty"`
	Streams int    `json:"streams"`
}

func locateStabilityEntries(cfg config.Config, rows []history.StabilityEvent) {
	var ips []string
	for i := range rows {
		if rows[i].EntryIP != "" {
			ips = append(ips, rows[i].EntryIP)
		}
	}
	regions := flight.EntryCountries(cfg, ips)
	for i := range rows {
		rows[i].EntryCountry = regions[rows[i].EntryIP]
	}
}

// Trace and download peers come from separate verified connections. Only
// share the offline IP lookup across them, never the address itself.
func locateEntries(cfg config.Config, events []history.ScoreEvent, samples []model.Sample, readings ...*dashboardReading) map[string]string {
	var ips []string
	for i := range events {
		e := &events[i]
		e.EntryCountry = ""
		if e.Kind != history.ScoreExit || e.Chain != "" || e.TraceAt == nil || e.IP == "" {
			e.EntryIP = ""
			continue
		}
		e.EntryIP = model.PublicPeerIP(e.EntryIP)
		if e.EntryIP != "" {
			ips = append(ips, e.EntryIP)
		}
	}
	for i := range samples {
		for _, ip := range samples[i].EntryIPs {
			if ip != "" {
				ips = append(ips, ip)
			}
		}
	}
	for _, r := range readings {
		if r != nil && r.Entry != nil {
			ips = append(ips, r.Entry.IP)
		}
	}
	regions := flight.EntryCountries(cfg, ips)
	for _, r := range readings {
		if r != nil && r.Entry != nil {
			r.Entry.Country = regions[r.Entry.IP]
		}
	}
	for i := range events {
		events[i].EntryCountry = regions[events[i].EntryIP]
	}
	return regions
}

func downloadEntries(s model.Sample, regions map[string]string) []entryLocation {
	if s.EntryIPs[0] == "" || !s.Profile.Known() || s.Scope != "front" || s.Error != "" || s.Failures > 0 || s.Mbps <= 0 {
		return nil
	}
	var entries []entryLocation
	for _, ip := range s.EntryIPs[:s.Profile.Streams] {
		if canonical, ok := model.CanonicalPublicIP(ip); !ok || canonical != ip {
			return nil
		}
		if i := slices.IndexFunc(entries, func(e entryLocation) bool { return e.IP == ip }); i >= 0 {
			entries[i].Streams++
		} else {
			entries = append(entries, entryLocation{IP: ip, Country: regions[ip], Streams: 1})
		}
	}
	return entries
}

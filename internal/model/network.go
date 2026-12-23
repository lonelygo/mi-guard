package model

import (
	"net/netip"
	"strings"
)

// PublicPeerIP accepts only a literal tracker peer. Resolving the server name
// later could identify a different address from the one the tunnel used.
func PublicPeerIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if peer, err := netip.ParseAddrPort(raw); err == nil {
		if peer.Port() == 0 {
			return ""
		}
		raw = peer.Addr().String()
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		raw = raw[1 : len(raw)-1]
	}
	if strings.Contains(raw, "%") {
		return ""
	}
	ip, _ := CanonicalPublicIP(raw)
	return ip
}

// CanonicalPublicIP returns the canonical text form of a public unicast IP.
// It deliberately rejects private, shared, documentation, benchmark and other
// non-routable ranges so telemetry cannot persist an internal endpoint as an
// observed public exit.
func CanonicalPublicIP(raw string) (string, bool) {
	address, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() ||
		address.IsLinkLocalUnicast() || address.IsUnspecified() || address.Is4In6() {
		return "", false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(address) {
			return "", false
		}
	}
	return address.String(), true
}

// NormalizeExitCountry validates an optional ISO 3166-1 alpha-2 country code.
func NormalizeExitCountry(raw string) (string, bool) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	if value == "" {
		return "", true
	}
	if len(value) != 2 || value[0] < 'A' || value[0] > 'Z' || value[1] < 'A' || value[1] > 'Z' {
		return "", false
	}
	return value, true
}

// NormalizeExitColo validates an optional short trace-provider location code.
func NormalizeExitColo(raw string) (string, bool) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	if value == "" {
		return "", true
	}
	if len(value) < 3 || len(value) > 8 || !asciiUpperAlphaNumeric(value) {
		return "", false
	}
	return value, true
}

// NormalizeExitWarp validates the optional Cloudflare trace WARP state.
func NormalizeExitWarp(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" || value == "off" || value == "on" || value == "plus" {
		return value, true
	}
	return "", false
}

func asciiUpperAlphaNumeric(value string) bool {
	for _, character := range []byte(value) {
		if character < 'A' || character > 'Z' {
			if character < '0' || character > '9' {
				return false
			}
		}
	}
	return true
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
}

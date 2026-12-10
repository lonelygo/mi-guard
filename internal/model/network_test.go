package model

import "testing"

func TestCanonicalPublicIP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{name: "IPv4", raw: "1.1.1.1", want: "1.1.1.1", ok: true},
		{name: "surrounding whitespace", raw: " \t2606:4700:4700:0:0:0:0:1111\n", want: "2606:4700:4700::1111", ok: true},
		{name: "invalid", raw: "not-an-ip"},
		{name: "private IPv4", raw: "10.0.0.1"},
		{name: "shared IPv4", raw: "100.64.0.1"},
		{name: "documentation IPv4", raw: "203.0.113.1"},
		{name: "benchmark IPv4", raw: "198.18.0.1"},
		{name: "reserved IPv4", raw: "240.0.0.1"},
		{name: "multicast IPv4", raw: "224.0.0.1"},
		{name: "link local IPv6", raw: "fe80::1"},
		{name: "documentation IPv6", raw: "2001:db8::1"},
		{name: "discard IPv6", raw: "100::1"},
		{name: "mapped IPv4", raw: "::ffff:1.1.1.1"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := CanonicalPublicIP(test.raw)
			if got != test.want || ok != test.ok {
				t.Fatalf("CanonicalPublicIP(%q) = %q, %t; want %q, %t", test.raw, got, ok, test.want, test.ok)
			}
		})
	}
}

func TestNormalizeExitMetadata(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		normalize func(string) (string, bool)
		raw       string
		want      string
		ok        bool
	}{
		{name: "empty country", normalize: NormalizeExitCountry, ok: true},
		{name: "country", normalize: NormalizeExitCountry, raw: " us ", want: "US", ok: true},
		{name: "long country", normalize: NormalizeExitCountry, raw: "USA"},
		{name: "numeric country", normalize: NormalizeExitCountry, raw: "U1"},
		{name: "empty colo", normalize: NormalizeExitColo, ok: true},
		{name: "colo", normalize: NormalizeExitColo, raw: " lax ", want: "LAX", ok: true},
		{name: "numeric colo", normalize: NormalizeExitColo, raw: "s1c2", want: "S1C2", ok: true},
		{name: "short colo", normalize: NormalizeExitColo, raw: "LA"},
		{name: "punctuated colo", normalize: NormalizeExitColo, raw: "LAX-1"},
		{name: "empty WARP", normalize: NormalizeExitWarp, ok: true},
		{name: "WARP", normalize: NormalizeExitWarp, raw: " PLUS ", want: "plus", ok: true},
		{name: "unknown WARP", normalize: NormalizeExitWarp, raw: "maybe"},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := test.normalize(test.raw)
			if got != test.want || ok != test.ok {
				t.Fatalf("normalize(%q) = %q, %t; want %q, %t", test.raw, got, ok, test.want, test.ok)
			}
		})
	}
}

package flight

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestGeoDATLongestPrefixCategoriesAmbiguityAndMappedIPv4(t *testing.T) {
	path := writeGeoDAT(t,
		geoDATEntry("CLOUDFLARE", false, geoDATCIDR("1.1.1.0", 24)),
		geoDATEntry("ROUTING-CATEGORY-WITH-A-LONG-DESCRIPTIVE-NAME", false, geoDATCIDR("1.1.1.0", 24)),
		geoDATEntry("US", false, geoDATCIDR("1.1.1.0", 24), geoDATCIDR("8.8.0.0", 16)),
		geoDATEntry("FR", false, geoDATCIDR("::ffff:5.5.5.0", 120)),
		geoDATEntry("CA", false, geoDATCIDR("8.8.8.0", 24)),
		geoDATEntry("US", false, geoDATCIDR("9.9.9.0", 24)),
		geoDATEntry("GB", false, geoDATCIDR("9.9.9.0", 24)),
		geoDATEntry("JP", true, geoDATCIDR("203.0.113.0", 24)),
	)
	db, err := openGeoDAT(path)
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{
		"1.1.1.1":        "US",
		"::ffff:1.1.1.1": "US",
		"8.8.8.8":        "CA",
		"8.8.4.4":        "US",
		"5.5.5.5":        "FR",
		"9.9.9.9":        "",
		"203.0.113.5":    "",
		"10.0.0.1":       "",
		"198.18.0.1":     "",
	} {
		if got := db.country(netip.MustParseAddr(raw)); got != want {
			t.Errorf("country(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestGeoDATIPv6AndNetworkMasking(t *testing.T) {
	path := writeGeoDAT(t,
		geoDATEntry("DE", false, geoDATCIDR("2001:db8:1234:5600::abcd", 56)),
		geoDATEntry("NL", false, geoDATCIDR("2001:db8:1234:5678::1", 64)),
	)
	db, err := openGeoDAT(path)
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{
		"2001:db8:1234:5678::99": "NL",
		"2001:db8:1234:56ff::99": "DE",
		"2001:db8:1234:5700::99": "",
	} {
		if got := db.country(netip.MustParseAddr(raw)); got != want {
			t.Errorf("country(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestGeoDATProto3MissingPrefixDefaultsToZero(t *testing.T) {
	path := writeGeoDAT(t, geoDATEntry("FR", false,
		geoDATMessage(geoDATBytes(1, netip.MustParseAddr("0.0.0.0").AsSlice()))))
	db, err := openGeoDAT(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.country(netip.MustParseAddr("11.22.33.44")); got != "FR" {
		t.Fatalf("country through implicit /0 = %q, want FR", got)
	}
}

func TestGeoDATRejectsMalformedAndUnsupportedFiles(t *testing.T) {
	validCIDR := geoDATCIDR("1.1.1.0", 24)
	badPrefix := geoDATMessage(geoDATBytes(1, netip.MustParseAddr("1.1.1.1").AsSlice()), geoDATUint(2, 33))
	badIP := geoDATMessage(geoDATBytes(1, []byte{1, 2, 3}), geoDATUint(2, 24))
	for name, data := range map[string][]byte{
		"empty":             {},
		"truncated length":  {0x0a, 0x80},
		"truncated fixed32": {0x0d, 1, 2, 3},
		"truncated fixed64": {0x09, 1, 2, 3, 4, 5, 6, 7},
		"large field":       append(geoDATVarint((uint64(1)<<29)<<3), 0),
		"bad prefix":        geoDATList(geoDATEntry("US", false, badPrefix)),
		"bad IP":            geoDATList(geoDATEntry("US", false, badIP)),
		"no country":        geoDATList(geoDATEntry("CLOUDFLARE", false, validCIDR)),
		"groups":            {0x0b, 0x0c},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "geoip.dat")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if db, err := openGeoDAT(path); err == nil {
				t.Fatalf("malformed database opened: %+v", db)
			}
		})
	}
}

func TestGeoDATRealDatabase(t *testing.T) {
	path := os.Getenv("MI_GUARD_GEODAT")
	if path == "" {
		t.Skip("MI_GUARD_GEODAT is not set")
	}
	db, err := openGeoDAT(path)
	if err != nil {
		t.Fatal(err)
	}
	prefixes := 0
	for _, rows := range db.v4 {
		prefixes += len(rows)
	}
	for _, rows := range db.v6 {
		prefixes += len(rows)
	}
	if prefixes == 0 {
		t.Fatal("real database produced an empty index")
	}
	for _, raw := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if got := db.country(netip.MustParseAddr(raw)); got != "" && region(got) != got {
			t.Errorf("country(%s) = %q, want an empty or two-letter region", raw, got)
		}
	}
}

func writeGeoDAT(t *testing.T, entries ...[]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "geoip.dat")
	if err := os.WriteFile(path, geoDATList(entries...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func geoDATList(entries ...[]byte) []byte {
	fields := make([][]byte, 0, len(entries))
	for _, entry := range entries {
		fields = append(fields, geoDATBytes(1, entry))
	}
	return geoDATMessage(fields...)
}

func geoDATEntry(code string, reverse bool, cidrs ...[]byte) []byte {
	fields := [][]byte{geoDATBytes(1, []byte(code))}
	for _, cidr := range cidrs {
		fields = append(fields, geoDATBytes(2, cidr))
	}
	if reverse {
		fields = append(fields, geoDATUint(3, 1))
	}
	return geoDATMessage(fields...)
}

func geoDATCIDR(raw string, prefix uint64) []byte {
	return geoDATMessage(geoDATBytes(1, netip.MustParseAddr(raw).AsSlice()), geoDATUint(2, prefix))
}

func geoDATMessage(fields ...[]byte) []byte {
	var result []byte
	for _, field := range fields {
		result = append(result, field...)
	}
	return result
}

func geoDATBytes(field uint64, value []byte) []byte {
	result := geoDATVarint(field<<3 | 2)
	result = append(result, geoDATVarint(uint64(len(value)))...)
	return append(result, value...)
}

func geoDATUint(field, value uint64) []byte {
	result := geoDATVarint(field << 3)
	return append(result, geoDATVarint(value)...)
}

func geoDATVarint(value uint64) []byte {
	var result []byte
	for value >= 0x80 {
		result = append(result, byte(value)|0x80)
		value >>= 7
	}
	return append(result, byte(value))
}

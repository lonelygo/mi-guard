package flight

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/mihomo"
)

func TestLiveMapUsesCoreRelativeDatabaseAndGeographicFallback(t *testing.T) {
	root := t.TempDir()
	guardDir, coreDir := filepath.Join(root, "guard"), filepath.Join(root, "core")
	for _, dir := range []string{guardDir, coreDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	guardPath := filepath.Join(guardDir, "guard.yaml")
	if err := os.WriteFile(guardPath, []byte("mihomo:\n  config_path: ../core/config.yaml\nflight_map:\n  country_database: country.mmdb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mmdb := filepath.Join(coreDir, "country.mmdb")
	// Routing databases can label an IP with the operator instead of a country.
	label := mmdbMap("country", mmdbMap("iso_code", mmdbString("CLOUDFLARE")))
	if err := os.WriteFile(mmdb, mmdbContents(24, 4, label, true), 0o600); err != nil {
		t.Fatal(err)
	}
	dat := geoDATList(geoDATEntry("CLOUDFLARE", false, geoDATCIDR("1.1.1.0", 24)),
		geoDATEntry("US", false, geoDATCIDR("1.1.1.0", 24)), geoDATEntry("JP", false, geoDATCIDR("8.8.8.0", 24)))
	if err := os.WriteFile(filepath.Join(coreDir, "GeoIP.DAT"), dat, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connections" {
			t.Errorf("unexpected controller request %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"connections":[
			{"id":"proxy","chains":["uplink"],"metadata":{"host":"sample.example","remoteDestination":"1.1.1.1:443"}},
			{"id":"direct","chains":["DIRECT"],"metadata":{"destinationIP":"8.8.8.8"}},
			{"id":"unknown","chains":["unlocated"],"metadata":{"host":"another.example","destinationIP":"198.18.0.1"}}
		]}`))
	}))
	defer srv.Close()

	read := func() Frame {
		t.Helper()
		cfg, err := config.LoadGuard(guardPath)
		if err != nil {
			t.Fatal(err)
		}
		m := New(cfg, mihomo.New(srv.URL, ""))
		defer m.Close()
		return m.frame(context.Background(), newLiveSession(m.managed))
	}
	f := read()
	if !f.Online || f.GeoNotice != "" || f.Activity == nil || f.Activity.Total.Active != 3 {
		t.Fatalf("unexpected frame: online=%v, notice=%q, activity=%+v", f.Online, f.GeoNotice, f.Activity)
	}
	byChain := map[string]liveRow{}
	for _, r := range f.Live {
		byChain[r.Chain] = r
	}
	if r := byChain["uplink"]; r.Entry == nil || r.Entry.ID != "US" || r.EntryIP != "1.1.1.1" || r.Target != nil {
		t.Fatalf("proxy peer was not mapped independently of domain: %+v", r)
	}
	loaded, err := config.LoadGuard(guardPath)
	if err != nil {
		t.Fatal(err)
	}
	lookup := EntryCountries(loaded, []string{"1.1.1.1", "8.8.8.8", "1.1.1.1", "192.168.0.1", "proxy.invalid"})
	if len(lookup) != 2 || lookup["1.1.1.1"] != "US" || lookup["8.8.8.8"] != "JP" {
		t.Fatalf("offline peer lookup differs from live map: %v", lookup)
	}
	if r := byChain["DIRECT"]; r.Target == nil || r.Target.ID != "JP" || r.Entry != nil {
		t.Fatalf("direct target not mapped: %+v", r)
	}
	if r := byChain["unlocated"]; r.ID == "" || r.Entry != nil || r.Exit != nil || r.Target != nil {
		t.Fatalf("unlocated route disappeared or acquired guessed geography: %+v", r)
	}

	// A working guard-relative override must still take precedence for each IP.
	override := filepath.Join(guardDir, "country.mmdb")
	if err := os.WriteFile(override, mmdbContents(24, 4, mmdbString("DE"), true), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, row := range read().Live {
		if row.Chain == "uplink" && (row.Entry == nil || row.Entry.ID != "DE") {
			t.Fatalf("guard-relative override lost precedence: %+v", row)
		}
	}
}

func TestLocalCountriesDiscoverMihomoDBAndReportInvalidOverride(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "GeoIP.Db"), mmdbContents(24, 4, mmdbString("GB"), true), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	cfg.Mihomo.ConfigPath = filepath.Join(dir, "core.yaml")
	cfg.FlightMap.CountryDB = filepath.Join(dir, "missing.mmdb")
	m := New(cfg, unavailable{})
	defer m.Close()
	if got := m.country.country(netip.MustParseAddr("8.8.8.8")); got != "GB" {
		t.Fatalf("country using fallback = %q", got)
	}
	if f := m.frame(context.Background(), nil); f.GeoNotice == "" {
		t.Fatal("missing preferred database was not reported")
	}
}

package flight

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/model"
)

// EntryCountries uses the same offline sources as the live map. No DNS or
// remote address lookup. A database upgrade can revise a historical label.
func EntryCountries(c config.Config, ips []string) map[string]string {
	if len(ips) == 0 {
		return nil
	}
	db := discoverCountry(c.FlightMap.CountryDB, c.FlightMap.CoreRelativeCountryDB, c.Mihomo.ConfigPath)
	defer db.close()
	countries := make(map[string]string)
	for _, ip := range ips {
		if _, cached := countries[ip]; cached {
			continue
		}
		if canonical, ok := model.CanonicalPublicIP(ip); ok && canonical == ip {
			countries[ip] = db.country(netip.MustParseAddr(canonical))
		}
	}
	return countries
}

type countryLookup interface {
	country(netip.Addr) string
}

type countrySources struct {
	readers               []countryLookup
	configuredUnavailable bool
}

func discoverCountry(explicit, relativeToCore, coreConfig string) *countrySources {
	var paths []string
	if explicit != "" {
		paths = append(paths, explicit)
	}
	if relativeToCore != "" {
		paths = append(paths, relativeToCore)
	}
	if coreConfig != "" {
		dir := filepath.Dir(coreConfig)
		entries, _ := os.ReadDir(dir)
		for _, name := range []string{"country.mmdb", "geoip.metadb", "geoip.db", "GeoLite2-Country.mmdb", "geoip.dat"} {
			for _, entry := range entries {
				if !entry.IsDir() && strings.EqualFold(entry.Name(), name) {
					paths = append(paths, filepath.Join(dir, entry.Name()))
				}
			}
		}
	}

	sources := &countrySources{configuredUnavailable: explicit != ""}
	var opened []os.FileInfo
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || slices.ContainsFunc(opened, func(file os.FileInfo) bool { return os.SameFile(info, file) }) {
			continue
		}
		if strings.EqualFold(filepath.Ext(path), ".dat") {
			dat := &localGeoDAT{path: path}
			// A secondary DAT can be large. Build its index only when a
			// higher-priority database cannot locate a public address.
			if len(sources.readers) == 0 && dat.load() == nil {
				continue
			}
			sources.readers = append(sources.readers, dat)
		} else {
			db, err := openCountry(path)
			if err != nil {
				continue
			}
			sources.readers = append(sources.readers, db)
		}
		opened = append(opened, info)
		if path == explicit || path == relativeToCore {
			sources.configuredUnavailable = false
		}
	}
	if len(sources.readers) == 0 {
		return nil
	}
	return sources
}

func (s *countrySources) close() {
	if s != nil {
		for _, reader := range s.readers {
			if db, ok := reader.(*CountryDB); ok {
				db.close()
			}
		}
	}
}

func (s *countrySources) country(addr netip.Addr) string {
	if s == nil || !publicGeoAddr(addr) {
		return ""
	}
	for _, reader := range s.readers {
		if code := reader.country(addr); code != "" {
			return code
		}
	}
	return ""
}

type localGeoDAT struct {
	path string
	once sync.Once
	db   *geoDAT
}

func (s *localGeoDAT) load() *geoDAT {
	s.once.Do(func() { s.db, _ = openGeoDAT(s.path) })
	return s.db
}

func (s *localGeoDAT) country(addr netip.Addr) string {
	if db := s.load(); db != nil {
		return db.country(addr)
	}
	return ""
}

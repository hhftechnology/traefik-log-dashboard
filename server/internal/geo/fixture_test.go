package geo_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

// Synthetic MMDB fixtures, built in each test from documentation ranges
// only (192.0.2.0/24, 198.51.100.0/24, 2001:db8::/32). No vendor database
// file is ever read or committed.

// fixtureBuilt is the build date every fixture carries.
var fixtureBuilt = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

type record struct {
	network string
	value   mmdbtype.Map
}

// geoIP2 is a GeoLite2-City style record; an empty city or nil coordinates
// leave those fields out.
func geoIP2(network, country, city string, latLon ...float64) record {
	m := mmdbtype.Map{
		"country": mmdbtype.Map{
			"iso_code": mmdbtype.String(country),
			"names":    mmdbtype.Map{"en": mmdbtype.String("Country " + country)},
		},
	}
	if city != "" {
		m["city"] = mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String(city)}}
	}
	if len(latLon) == 2 {
		m["location"] = mmdbtype.Map{
			"latitude":        mmdbtype.Float64(latLon[0]),
			"longitude":       mmdbtype.Float64(latLon[1]),
			"accuracy_radius": mmdbtype.Uint16(50),
		}
	} else {
		m["location"] = mmdbtype.Map{"accuracy_radius": mmdbtype.Uint16(1000)}
	}
	return record{network, m}
}

// ipinfoLite is an IPinfo Lite style record: flat fields, country level.
func ipinfoLite(network, countryCode string) record {
	return record{network, mmdbtype.Map{
		"country":        mmdbtype.String("Country " + countryCode),
		"country_code":   mmdbtype.String(countryCode),
		"continent":      mmdbtype.String("Europe"),
		"continent_code": mmdbtype.String("EU"),
		"asn":            mmdbtype.String("AS64496"),
		"as_name":        mmdbtype.String("Example Network"),
		"as_domain":      mmdbtype.String("example.net"),
	}}
}

// buildFixture returns an MMDB file's bytes.
func buildFixture(t *testing.T, databaseType string, records ...record) []byte {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{
		DatabaseType:            databaseType,
		BuildEpoch:              fixtureBuilt.Unix(),
		IncludeReservedNetworks: true,
		IPVersion:               6,
		RecordSize:              24,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		_, n, err := net.ParseCIDR(r.network)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Insert(n, r.value); err != nil {
			t.Fatalf("insert %s: %v", r.network, err)
		}
	}
	f, err := os.CreateTemp(t.TempDir(), "fixture-*.mmdb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteTo(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// writeFixture writes an MMDB file to dir/name and returns its path.
func writeFixture(t *testing.T, dir, name, databaseType string, records ...record) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buildFixture(t, databaseType, records...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// cityFixture is the GeoLite2-City style file most tests use.
func cityFixture() []record {
	return []record{
		geoIP2("192.0.2.0/24", "de", "Berlin", 52.52, 13.405),
		geoIP2("198.51.100.0/25", "US", "Springfield"),     // no coordinates
		geoIP2("198.51.100.128/25", "GB", "", 51.5, -0.12), // no city
		geoIP2("2001:db8::/32", "FR", "Paris", 48.8566, 2.3522),
		geoIP2("10.0.0.0/8", "DE", "Private"), // never looked up
	}
}

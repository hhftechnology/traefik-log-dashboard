// Package geotest builds synthetic MMDB files for tests in other packages.
// Only test files import it. Every network it writes is made up: use
// documentation ranges (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24,
// 2001:db8::/32). No vendor database file is ever read or committed.
package geotest

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

// Network maps a range to a country, GeoLite2-City style, with no city or
// coordinates.
type Network struct {
	CIDR    string
	Country string
}

// PlaceNetwork maps a range to a country, region, city and point,
// GeoLite2-City style. Empty fields and nil coordinates are left out of
// the record.
type PlaceNetwork struct {
	CIDR       string
	Country    string
	RegionCode string
	Region     string
	City       string
	Latitude   *float64
	Longitude  *float64
}

// WriteCity writes a GeoLite2-City style file with the networks to dir and
// returns its path.
func WriteCity(t testing.TB, dir string, networks ...Network) string {
	t.Helper()
	places := make([]PlaceNetwork, len(networks))
	for i, n := range networks {
		places[i] = PlaceNetwork{CIDR: n.CIDR, Country: n.Country}
	}
	return WritePlaces(t, dir, "GeoLite2-City", places...)
}

// WritePlaces writes a GeoIP2-layout file of the given database type
// (such as GeoLite2-City or GeoLite2-Country) with the networks to dir and
// returns its path.
func WritePlaces(t testing.TB, dir, databaseType string, networks ...PlaceNetwork) string {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{
		DatabaseType:            databaseType,
		IncludeReservedNetworks: true,
		IPVersion:               6,
		RecordSize:              24,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range networks {
		_, cidr, err := net.ParseCIDR(n.CIDR)
		if err != nil {
			t.Fatal(err)
		}
		v := mmdbtype.Map{"country": mmdbtype.Map{"iso_code": mmdbtype.String(n.Country)}}
		if n.RegionCode != "" || n.Region != "" {
			sub := mmdbtype.Map{"iso_code": mmdbtype.String(n.RegionCode)}
			if n.Region != "" {
				sub["names"] = mmdbtype.Map{"en": mmdbtype.String(n.Region)}
			}
			v["subdivisions"] = mmdbtype.Slice{sub}
		}
		if n.City != "" {
			v["city"] = mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String(n.City)}}
		}
		if n.Latitude != nil && n.Longitude != nil {
			v["location"] = mmdbtype.Map{"latitude": mmdbtype.Float64(*n.Latitude), "longitude": mmdbtype.Float64(*n.Longitude)}
		}
		if err := w.Insert(cidr, v); err != nil {
			t.Fatalf("insert %s: %v", n.CIDR, err)
		}
	}
	path := filepath.Join(dir, "geotest.mmdb")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteTo(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

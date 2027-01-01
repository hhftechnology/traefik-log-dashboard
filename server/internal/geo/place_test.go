package geo

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo/geotest"
)

func f(v float64) *float64 { return &v }

// TestPlaceOfCityFile: one lookup gives country, region, city and a point
// rounded to 0.01 degree; a missing region or city stays empty, private
// and unlisted addresses keep the country keys CountryKey gives, and no
// remote provider is asked.
func TestPlaceOfCityFile(t *testing.T) {
	path := geotest.WritePlaces(t, t.TempDir(), "GeoLite2-City",
		geotest.PlaceNetwork{CIDR: "192.0.2.0/25", Country: "DE", RegionCode: "by", Region: "Bavaria", City: "Munich", Latitude: f(48.13743), Longitude: f(11.57549)},
		geotest.PlaceNetwork{CIDR: "192.0.2.128/25", Country: "DE"},
		geotest.PlaceNetwork{CIDR: "2001:db8::/48", Country: "FR", RegionCode: "IDF", Region: "Île-de-France", City: "Paris"},
		geotest.PlaceNetwork{CIDR: "198.51.100.0/24", Country: "US", RegionCode: "NOT-A-CODE", City: "A|B"},
	)
	rem := &countingRemote{known: map[netip.Addr]Location{netip.MustParseAddr("203.0.113.1"): {CountryCode: "US", City: "X"}}}
	r := New(Options{Path: path, Remote: rem})
	if !r.Status().Cities || !r.CitiesAvailable() {
		t.Fatal("a City file reports no cities")
	}
	munich := r.PlaceOf("192.0.2.9", "")
	if munich.Country != "DE" || munich.RegionCode != "BY" || munich.Region != "Bavaria" || munich.City != "Munich" {
		t.Fatalf("Munich = %+v", munich)
	}
	if *munich.Latitude != 48.14 || *munich.Longitude != 11.58 {
		t.Fatalf("point = %v,%v, want 48.14,11.58", *munich.Latitude, *munich.Longitude)
	}
	for _, c := range []struct{ host, region, city string }{
		{"192.0.2.9", "DE|BY", "DE|BY|Munich"},
		{"192.0.2.200", "DE|-", "DE|-|-"},
		{"2001:db8::1", "FR|IDF", "FR|IDF|Paris"},
		{"198.51.100.1", "US|-", "US|-|A/B"}, // bad code dropped, separator replaced
		{"203.0.113.1", "", ""},              // only the remote knows it
		{"10.0.0.1", "", ""},
	} {
		p := r.PlaceOf(c.host, "")
		if p.RegionKey() != c.region || p.CityKey() != c.city {
			t.Errorf("%s: keys %q %q, want %q %q", c.host, p.RegionKey(), p.CityKey(), c.region, c.city)
		}
	}
	if p := r.PlaceOf("10.0.0.1", ""); p.Country != CountryPrivate {
		t.Errorf("private = %+v", p)
	}
	if p := r.PlaceOf("203.0.113.1", ""); p.Country != CountryUnknown {
		t.Errorf("remote-only = %+v", p)
	}
	if rem.calls.Load() != 0 {
		t.Fatalf("PlaceOf asked the remote %d times", rem.calls.Load())
	}
}

// TestCountryFileHasNoCities: a Country file and IPinfo Lite give the
// country and never a region or a city, and say so in the status.
func TestCountryFileHasNoCities(t *testing.T) {
	path := geotest.WritePlaces(t, t.TempDir(), "GeoLite2-Country",
		geotest.PlaceNetwork{CIDR: "192.0.2.0/24", Country: "DE"})
	r := New(Options{Path: path})
	if r.Status().Cities || r.CitiesAvailable() {
		t.Fatal("a Country file reports cities")
	}
	p := r.PlaceOf("192.0.2.1", "")
	if p.Country != "DE" || p.CityKey() != "DE|-|-" {
		t.Fatalf("place = %+v, key %q", p, p.CityKey())
	}
	if hasCities(schemaIPinfo, "ipinfo lite city") {
		t.Fatal("IPinfo Lite reports cities")
	}
	if New(Options{}).CitiesAvailable() {
		t.Fatal("no file reports cities")
	}
}

func TestSplitPlaceKey(t *testing.T) {
	for _, c := range []struct {
		key, country, region, city string
		ok                         bool
	}{
		{"DE|BY|Munich", "DE", "BY", "Munich", true},
		{"DE|-|-", "DE", "", "", true},
		{"DE|BY", "DE", "BY", "", true},
		{"DE", "", "", "", false},
		{"private|-|-", "", "", "", false},
		{"FR|IDF|Saint-Denis|x", "FR", "IDF", "Saint-Denis|x", true},
	} {
		co, re, ci, ok := SplitPlaceKey(c.key)
		if co != c.country || re != c.region || ci != c.city || ok != c.ok {
			t.Errorf("SplitPlaceKey(%q) = %q %q %q %v", c.key, co, re, ci, ok)
		}
	}
	long := Place{Country: "DE", RegionCode: "BY", City: strings.Repeat("é", 200)}
	if k := long.CityKey(); len(k) > MaxPlaceKey || !strings.HasPrefix(k, "DE|BY|") {
		t.Fatalf("long key %d bytes", len(k))
	}
}

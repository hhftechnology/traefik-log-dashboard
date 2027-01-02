package analytics

import (
	"fmt"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

func pt(v float64) *float64 { return &v }

func geoRec(country, region, city, service, router string) Record {
	p := geo.Place{Country: country, RegionCode: region, City: city}
	if city != "" {
		p.Region, p.Latitude, p.Longitude = "Region "+region, pt(48.14), pt(11.58)
	}
	return Record{Country: country, Place: p, Service: service, Router: router}
}

// TestGeoSummaryAddsUp: every list adds up to the requests, private and
// unknown requests land in the country lists and in the city lists' Other,
// and a stored form reads back the same.
func TestGeoSummaryAddsUp(t *testing.T) {
	g := NewGeoSummary()
	g.AddGeo(geoRec("DE", "BY", "Munich", "web", "r-web"), true)
	g.AddGeo(geoRec("DE", "BY", "Munich", "api", "r-api"), true)
	g.AddGeo(geoRec("DE", "", "", "web", "r-web"), true)
	g.AddGeo(geoRec(geo.CountryPrivate, "", "", "web", "r-web"), true)
	g.AddGeo(geoRec(geo.CountryUnknown, "", "", "", ""), true)
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	if g.CountryService.Items["DE|web"] != 2 || g.CountryService.Items["private|web"] != 1 ||
		g.CountryService.Items["unknown|not_available"] != 1 {
		t.Fatalf("country by service = %v", g.CountryService.Items)
	}
	if g.Cities.Items["DE|BY|Munich"] != 2 || g.Cities.Items["DE|-|-"] != 1 || g.Cities.Other != 2 {
		t.Fatalf("cities = %+v", g.Cities)
	}
	if g.CityService.Items["DE|BY|Munich|api"] != 1 || g.RegionNames["DE|BY"] != "Region BY" || g.Points["DE|BY|Munich"] != [2]float64{48.14, 11.58} {
		t.Fatalf("city by service %v names %v points %v", g.CityService.Items, g.RegionNames, g.Points)
	}
	b, err := g.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeGeo(b)
	if err != nil {
		t.Fatal(err)
	}
	if back.Requests != 5 || back.Cities.Items["DE|BY|Munich"] != 2 || back.Points["DE|BY|Munich"] != g.Points["DE|BY|Munich"] {
		t.Fatalf("read back %+v", back)
	}
	if _, err := DecodeGeo([]byte("not gzip")); err == nil {
		t.Fatal("a damaged row was read")
	}
}

// TestGeoSummaryCitiesOffAndMinute: without cities only the country lists
// count; DropCities clears a minute row's city lists and it still checks;
// a row that mixes minutes with and without cities still reads.
func TestGeoSummaryCitiesOffAndMinute(t *testing.T) {
	off := NewGeoSummary()
	off.AddGeo(geoRec("DE", "BY", "Munich", "web", "r"), false)
	if off.HasCities() || off.Cities.Total() != 0 || off.CountryService.Total() != 1 {
		t.Fatalf("cities off = %+v", off)
	}
	on := NewGeoSummary()
	on.AddGeo(geoRec("FR", "IDF", "Paris", "web", "r"), true)
	hour := NewGeoSummary()
	hour.Merge(off)
	hour.Merge(on)
	if err := hour.Check(); err != nil || hour.Requests != 2 || hour.Cities.Total() != 1 {
		t.Fatalf("mixed hour %+v %v", hour, err)
	}
	on.DropCities()
	if err := on.Check(); err != nil || on.HasCities() || on.Points != nil {
		t.Fatalf("dropped %+v %v", on, err)
	}
}

// TestGeoSummaryCaps: the region and city lists by service keep GeoCap
// entries and the country lists DimensionCap, the rest in Other, and the
// totals stay exact after merging.
func TestGeoSummaryCaps(t *testing.T) {
	a, b := NewGeoSummary(), NewGeoSummary()
	for i := range 700 {
		a.AddGeo(geoRec("DE", "BY", "Munich", fmt.Sprintf("svc-%03d", i), "r"), true)
		b.AddGeo(geoRec("DE", "BY", "Munich", fmt.Sprintf("svc-%03d", i+700), "r"), true)
	}
	a.Merge(b)
	if len(a.CityService.Items) != GeoCap || a.CityService.Total() != 1400 {
		t.Fatalf("city by service kept %d, total %d", len(a.CityService.Items), a.CityService.Total())
	}
	if len(a.CountryService.Items) != DimensionCap || a.CountryService.Total() != 1400 {
		t.Fatalf("country by service kept %d", len(a.CountryService.Items))
	}
	if err := a.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestSplitGeoKey(t *testing.T) {
	for _, c := range []struct {
		key         string
		parts       int
		place, name string
		ok          bool
	}{
		{"DE|web@docker", 1, "DE", "web@docker", true},
		{"DE|BY|web", 2, "DE|BY", "web", true},
		{"DE|BY|Munich|a|b", 3, "DE|BY|Munich", "a|b", true},
		{"DE", 1, "", "", false},
	} {
		p, n, ok := SplitGeoKey(c.key, c.parts)
		if p != c.place || n != c.name || ok != c.ok {
			t.Errorf("SplitGeoKey(%q, %d) = %q %q %v", c.key, c.parts, p, n, ok)
		}
	}
}

// TestGeoTrimOverBoundsKeys: adding many rows keeps each list within
// factor times its cap, counting the trimmed requests as other.
func TestGeoTrimOverBoundsKeys(t *testing.T) {
	total := NewGeoSummary()
	for row := range 20 {
		g := NewGeoSummary()
		for i := range 600 {
			g.AddGeo(geoRec("DE", "BY", fmt.Sprintf("City %d-%d", row, i), fmt.Sprintf("svc-%d-%d", row, i), "r"), true)
		}
		g.Trim()
		total.Add(g)
		total.TrimOver(4)
		for _, l := range total.lists() {
			if len(l.t.Items) > 4*l.cap {
				t.Fatalf("row %d: a list holds %d keys, cap %d", row, len(l.t.Items), l.cap)
			}
		}
	}
	total.Trim()
	if err := total.Check(); err != nil {
		t.Fatal(err)
	}
	if total.Requests != 20*600 || total.CountryService.Total() != total.Requests || total.Cities.Other == 0 {
		t.Fatalf("requests %d, country list %d, cities other %d", total.Requests, total.CountryService.Total(), total.Cities.Other)
	}
}

// TestGeoPruneKeepsPlacesOtherListsName: a city trimmed from Cities keeps
// its point and its region's name while a service or router list still
// counts it.
func TestGeoPruneKeepsPlacesOtherListsName(t *testing.T) {
	g := NewGeoSummary()
	g.AddGeo(geoRec("DE", "BY", "Munich", "web", "r-web"), true)
	delete(g.Cities.Items, "DE|BY|Munich")
	delete(g.Regions.Items, "DE|BY")
	g.Cities.Other++
	g.Regions.Other++
	g.prune()
	if _, ok := g.Points["DE|BY|Munich"]; !ok || g.RegionNames["DE|BY"] == "" {
		t.Fatalf("points %v, names %v", g.Points, g.RegionNames)
	}
	for _, t2 := range []*TopK{&g.RegionService, &g.CityService, &g.CityRouter} {
		t2.Items = nil
	}
	g.prune()
	if len(g.Points) != 0 || len(g.RegionNames) != 0 {
		t.Fatalf("unreferenced kept: points %v, names %v", g.Points, g.RegionNames)
	}
}

// TestGeoPruneKeepsRegionOfKeptCity: a city the city list kept keeps its
// region's name, even when the region list and every breakdown list
// dropped the region.
func TestGeoPruneKeepsRegionOfKeptCity(t *testing.T) {
	g := NewGeoSummary()
	g.AddGeo(geoRec("DE", "BY", "Munich", "web", "r-web"), true)
	delete(g.Regions.Items, "DE|BY")
	g.Regions.Other++
	for _, l := range []*TopK{&g.RegionService, &g.CityService, &g.CityRouter} {
		l.Other += l.Total()
		l.Items = nil
	}
	g.prune()
	if g.RegionNames["DE|BY"] != "Region BY" {
		t.Fatalf("region name of a kept city dropped: %v", g.RegionNames)
	}
	if _, ok := g.Points["DE|BY|Munich"]; !ok {
		t.Fatalf("point of a kept city dropped: %v", g.Points)
	}
}

package httpapi

import (
	"fmt"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

// wideCountry counts, for one country, requests in more regions than the
// region list keeps, plus requests counted with city collection off.
func wideCountry(regions, uncollected int) *analytics.GeoSummary {
	g := analytics.NewGeoSummary()
	for i := range regions {
		code := fmt.Sprintf("R%04d", i)
		// Region 0 gets the most requests, so the cap drops the last ones.
		for range 1 + (regions-i)/100 {
			g.AddGeo(analytics.Record{Service: "web", Country: "DE",
				Place: geo.Place{Country: "DE", RegionCode: code, Region: code, City: "Town"}}, true)
		}
	}
	for range uncollected {
		g.AddGeo(analytics.Record{Service: "web", Country: "DE"}, false)
	}
	g.Trim()
	return g
}

// TestGeographyParentCounts: a parent's count is read from a list of its
// own; known places a capped list dropped count as other, requests
// counted with city collection off as not collected, and neither as not
// known.
func TestGeographyParentCounts(t *testing.T) {
	const regions, uncollected = analytics.DimensionCap + 40, 7
	g := wideCountry(regions, uncollected)
	if g.Overflow(&g.Regions) == 0 {
		t.Fatal("the region list kept every region; the test needs it capped")
	}
	var kept int64
	for k, n := range g.Regions.Items {
		if c, _, _, ok := geo.SplitPlaceKey(k); ok && c == "DE" {
			kept += n
		}
	}
	parent, collected, approx := parentCounts(g, &g.Regions, "DE", nil, kept)
	if parent != g.Requests || parent != g.Countries.Items["DE"] {
		t.Fatalf("parent = %d, want every request %d", parent, g.Requests)
	}
	if parent-collected != uncollected {
		t.Fatalf("not collected = %d, want %d", parent-collected, uncollected)
	}
	if capLoss := collected - kept; capLoss != g.Overflow(&g.Regions) || capLoss == 0 {
		t.Fatalf("cap loss = %d, want the region list's overflow %d", capLoss, g.Overflow(&g.Regions))
	}
	if !approx {
		t.Fatal("a capped region list is not marked approximate")
	}

	// Inside a region the list kept, the region's own count is the total.
	in := "R0000"
	parent, collected, approx = parentCounts(g, &g.Cities, "DE", &in, 0)
	if parent != g.Regions.Items["DE"+geo.PlaceSep+in] || collected != parent {
		t.Fatalf("region parent = %d/%d, want %d", parent, collected, g.Regions.Items["DE"+geo.PlaceSep+in])
	}
	_ = approx
	// A region the list dropped falls back to its cities, marked approximate.
	gone := fmt.Sprintf("R%04d", regions-1)
	if _, ok := g.Regions.Items["DE"+geo.PlaceSep+gone]; ok {
		t.Fatalf("region %s was kept; the test needs it dropped", gone)
	}
	if parent, _, approx = parentCounts(g, &g.Cities, "DE", &gone, 3); parent != 3 || !approx {
		t.Fatalf("dropped region = %d approximate %v, want 3 and approximate", parent, approx)
	}
}

// TestGeographyParentCountsLegacyRows: rows stored before the country
// lists existed fall back to the service list, marked approximate.
func TestGeographyParentCountsLegacyRows(t *testing.T) {
	g := wideCountry(3, 2)
	g.Countries, g.CityCountries = analytics.TopK{}, analytics.TopK{}
	parent, collected, approx := parentCounts(g, &g.Regions, "DE", nil, g.Regions.Total())
	if parent != g.Requests || collected != g.Regions.Total() || !approx {
		t.Fatalf("legacy = %d/%d approximate %v", parent, collected, approx)
	}
}

// TestGeographyUnknownCityPastCap: with a region's city list full, a
// request whose city the database does not know stays not known, and
// only the known city the cap dropped counts as other.
func TestGeographyUnknownCityPastCap(t *testing.T) {
	g := analytics.NewGeoSummary()
	for i := range analytics.DimensionCap + 1 {
		// The first city gets two requests, so the cap drops a known one.
		for range 1 + min(1, max(0, 1-i)) {
			g.AddGeo(analytics.Record{Service: "web", Country: "DE",
				Place: geo.Place{Country: "DE", RegionCode: "BY", Region: "Bavaria", City: fmt.Sprintf("Town %04d", i)}}, true)
		}
	}
	g.AddGeo(analytics.Record{Service: "web", Country: "DE", Place: geo.Place{Country: "DE", RegionCode: "BY", Region: "Bavaria"}}, true)
	g.Trim()
	region := "BY"
	shown, c := childCounts(g, &g.Cities, "DE|BY|", 3, "DE", &region, 100)
	var sum int64
	for _, e := range shown {
		sum += e.requests
	}
	if c.notKnown != 1 {
		t.Fatalf("not known = %d, want the one request with no city", c.notKnown)
	}
	if c.parent != int64(analytics.DimensionCap)+3 || c.notCollected != 0 {
		t.Fatalf("parent = %d, not collected = %d", c.parent, c.notCollected)
	}
	if sum+c.notKnown+c.notCollected+c.other != c.parent {
		t.Fatalf("rows %d + not known %d + not collected %d + other %d != %d", sum, c.notKnown, c.notCollected, c.other, c.parent)
	}
	// The same at the country level, for a request with no region.
	g.AddGeo(analytics.Record{Service: "web", Country: "DE", Place: geo.Place{Country: "DE"}}, true)
	if _, c = childCounts(g, &g.Regions, "DE|", 2, "DE", nil, 100); c.notKnown != 1 {
		t.Fatalf("country not known = %d, want 1: only the request with no region", c.notKnown)
	}
}

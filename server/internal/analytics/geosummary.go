package analytics

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

// GeoCap is the most entries the place-by-service and place-by-router
// lists of regions and cities keep per row; the country lists and the
// place lists keep DimensionCap.
const GeoCap = 500

// GeoSep joins a place key and a service or router name in the
// breakdown's keys: "DE|web@docker", "DE|BY|web@docker",
// "DE|BY|Munich|web@docker". A country key never holds it and a city name
// has it replaced, so the name is whatever follows the place's parts.
const GeoSep = geo.PlaceSep

// GeoSummary is the geography breakdown of one agent's records over one
// bucket (T27.4): where requests came from, by service and router. Every
// list merges exactly and its entries plus Other equal Requests, so a
// total never depends on how many entries are kept. It never holds a
// client address.
type GeoSummary struct {
	// Requests is every request counted, private and unknown included.
	Requests int64
	// Unplaced counts the requests with city collection on and no known
	// country; the region and city lists hold them in Other, so the rest
	// of their Other is entries past a cap (Overflow).
	Unplaced int64

	// CountryService and CountryRouter key a country (an ISO code,
	// geo.CountryPrivate or geo.CountryUnknown) with a service or router.
	CountryService TopK
	CountryRouter  TopK
	// Countries keys a country alone, so a country's count never depends
	// on which of its services or routers a capped list kept. Rows stored
	// before it existed lack it: Countries then counts fewer than Requests.
	Countries TopK

	// The lists below are kept only when city collection is on. Their
	// requests are those from a known country; the rest go to Other, so
	// they still add up to Requests.
	Regions       TopK // region keys, "DE|BY"
	Cities        TopK // city keys, "DE|BY|Munich"
	RegionService TopK // region key | service
	CityService   TopK // city key | service
	CityRouter    TopK // city key | router
	// CityCountries keys a country alone, counting the requests of the
	// minutes city collection was on, so a country's requests counted
	// without it are Countries less CityCountries. Rows stored before it
	// existed lack it: it then counts fewer than Regions.
	CityCountries TopK
	// Unlocated counts, with city collection on, the requests from a known
	// country whose region the database does not know, keyed by the
	// country ("DE"), and those whose city it does not know in a known
	// region, keyed by the region ("DE|BY"). The region and city lists
	// count them too, but a full list can push them into Other with the
	// known places it dropped; this list keeps them apart.
	Unlocated TopK

	// RegionNames are regions' English names and Points cities' points
	// (rounded to 0.01 degree), for the keys the lists hold.
	RegionNames map[string]string
	Points      map[string][2]float64
}

// NewGeoSummary returns an empty geography summary.
func NewGeoSummary() *GeoSummary { return &GeoSummary{} }

// AddGeo counts one record. cities says whether regions and cities are
// collected.
func (g *GeoSummary) AddGeo(r Record, cities bool) {
	g.Requests++
	country := r.Country
	if country == "" {
		country = geo.CountryUnknown
	}
	svc, rtr := keyOf(r.Service), keyOf(r.Router)
	g.CountryService.Add(geoKey(country, svc), 1)
	g.CountryRouter.Add(geoKey(country, rtr), 1)
	g.Countries.Add(country, 1)
	if !cities {
		return
	}
	p := r.Place
	if !p.Known() {
		g.Unplaced++
		for _, t := range g.cityLists() {
			t.Other++
		}
		return
	}
	rk, ck := p.RegionKey(), p.CityKey()
	g.CityCountries.Add(p.Country, 1)
	switch {
	case strings.TrimSpace(p.RegionCode) == "" || strings.TrimSpace(p.RegionCode) == geo.NoValue:
		g.Unlocated.Add(p.Country, 1)
	case strings.TrimSpace(p.City) == "" || strings.TrimSpace(p.City) == geo.NoValue:
		g.Unlocated.Add(rk, 1)
	}
	g.Regions.Add(rk, 1)
	g.Cities.Add(ck, 1)
	g.RegionService.Add(geoKey(rk, svc), 1)
	g.CityService.Add(geoKey(ck, svc), 1)
	g.CityRouter.Add(geoKey(ck, rtr), 1)
	if p.Region != "" {
		if g.RegionNames == nil {
			g.RegionNames = map[string]string{}
		}
		g.RegionNames[rk] = cutName(p.Region)
	}
	if p.Latitude != nil && p.Longitude != nil {
		if g.Points == nil {
			g.Points = map[string][2]float64{}
		}
		g.Points[ck] = [2]float64{*p.Latitude, *p.Longitude}
	}
}

// cityLists are the lists kept only with city collection on.
func (g *GeoSummary) cityLists() []*TopK {
	return []*TopK{&g.Regions, &g.Cities, &g.RegionService, &g.CityService, &g.CityRouter, &g.CityCountries}
}

// lists are all lists with their caps.
func (g *GeoSummary) lists() []struct {
	t   *TopK
	cap int
} {
	return []struct {
		t   *TopK
		cap int
	}{
		{&g.CountryService, DimensionCap}, {&g.CountryRouter, DimensionCap},
		{&g.Regions, DimensionCap}, {&g.Cities, DimensionCap},
		{&g.RegionService, GeoCap}, {&g.CityService, GeoCap}, {&g.CityRouter, GeoCap},
		{&g.Countries, DimensionCap}, {&g.CityCountries, DimensionCap}, {&g.Unlocated, DimensionCap},
	}
}

// Merge adds o into g, keeping each list to its cap.
func (g *GeoSummary) Merge(o *GeoSummary) {
	g.Add(o)
	g.Trim()
}

// Add adds o into g without keeping the lists to their caps, so many rows
// can be added with one Trim at the end: trimming after every row sorts
// every list each time, and a reader of a long range adds hundreds of rows.
func (g *GeoSummary) Add(o *GeoSummary) {
	g.Requests += o.Requests
	g.Unplaced += o.Unplaced
	ol := o.lists()
	for i, l := range g.lists() {
		addItems(l.t, ol[i].t)
	}
	for k, v := range o.RegionNames {
		if g.RegionNames == nil {
			g.RegionNames = map[string]string{}
		}
		g.RegionNames[k] = v
	}
	for k, v := range o.Points {
		if g.Points == nil {
			g.Points = map[string][2]float64{}
		}
		g.Points[k] = v
	}
}

// TrimOver trims the lists that have grown past factor times their cap,
// so adding many rows keeps a bounded number of keys.
func (g *GeoSummary) TrimOver(factor int) {
	trimmed := false
	for _, l := range g.lists() {
		if len(l.t.Items) > factor*l.cap {
			trimTo(l.t, l.cap)
			trimmed = true
		}
	}
	if trimmed {
		g.prune()
	}
}

// Trim keeps each list to its cap, moving the smallest entries to Other.
func (g *GeoSummary) Trim() {
	for _, l := range g.lists() {
		trimTo(l.t, l.cap)
	}
	g.prune()
}

// DropCities removes the region and city lists, counting nothing: the
// minute rows keep countries only (decision G3), so short ranges read
// cities from hour rows.
func (g *GeoSummary) DropCities() {
	for _, t := range g.cityLists() {
		*t = TopK{}
	}
	g.Unlocated = TopK{}
	g.Unplaced = 0
	g.RegionNames, g.Points = nil, nil
}

// CountriesComplete reports whether Countries counts every request, so
// none of the rows read was stored before it existed.
func (g *GeoSummary) CountriesComplete() bool { return g.Countries.Total() == g.Requests }

// CityCountriesComplete reports whether CityCountries counts every
// request the region list counts, so none of the rows read was stored
// before it existed.
func (g *GeoSummary) CityCountriesComplete() bool {
	return g.CityCountries.Total() == g.Regions.Total()
}

// HasCities reports whether any region or city was counted.
func (g *GeoSummary) HasCities() bool {
	return g.Regions.Total() > 0
}

// Overflow is how many of a region or city list's requests went to Other
// because the list was full, not because the place was unknown.
func (g *GeoSummary) Overflow(t *TopK) int64 {
	return max(t.Other-g.Unplaced, 0)
}

// prune drops names and points whose key no list holds any more.
// A region or city another list still names keeps its name or point:
// lists are trimmed apart, so a city can leave Cities while a service or
// router list still counts it, and its answer still needs the point.
func (g *GeoSummary) prune() {
	if len(g.RegionNames) == 0 && len(g.Points) == 0 {
		return
	}
	regions, cities := map[string]bool{}, map[string]bool{}
	for k := range g.Regions.Items {
		regions[k] = true
	}
	for k := range g.Cities.Items {
		cities[k] = true
		if rk, _, ok := SplitGeoKey(k, 2); ok {
			regions[rk] = true
		}
	}
	for k := range g.RegionService.Items {
		if pl, _, ok := SplitGeoKey(k, 2); ok {
			regions[pl] = true
		}
	}
	for _, t := range []*TopK{&g.CityService, &g.CityRouter} {
		for k := range t.Items {
			if pl, _, ok := SplitGeoKey(k, 3); ok {
				cities[pl] = true
				if rk, _, ok := SplitGeoKey(pl, 2); ok {
					regions[rk] = true
				}
			}
		}
	}
	maps.DeleteFunc(g.RegionNames, func(k string, _ string) bool { return !regions[k] })
	maps.DeleteFunc(g.Points, func(k string, _ [2]float64) bool { return !cities[k] })
}

// addItems adds o into t keeping every entry; TopK.Merge would trim to
// DimensionCap, sorting the list, each time.
func addItems(t, o *TopK) {
	t.Other += o.Other
	if len(o.Items) == 0 {
		return
	}
	if t.Items == nil {
		t.Items = make(map[string]int64, len(o.Items))
	}
	for k, n := range o.Items {
		t.Items[k] += n
	}
}

// trimTo moves the smallest entries of t past n to Other.
func trimTo(t *TopK, n int) {
	if len(t.Items) <= n {
		return
	}
	for _, e := range t.Sorted()[n:] {
		t.Other += e.Requests
		delete(t.Items, e.Key)
	}
}

// Check reports whether every list adds up to Requests.
func (g *GeoSummary) Check() error {
	if g.Requests < 0 || g.Unplaced < 0 || g.Unplaced > g.Requests {
		return errors.New("negative or impossible counts")
	}
	// The country lists count every request. The region and city lists
	// count the requests of the minutes city collection was on, so they
	// may count fewer, never more.
	for i, l := range g.lists() {
		tot := l.t.Total()
		if (i < 2 && tot != g.Requests) || tot > g.Requests {
			return fmt.Errorf("list %d counts %d of %d requests", i, tot, g.Requests)
		}
	}
	return nil
}

// geoKey joins a place key and a name.
func geoKey(place, name string) string {
	return place + GeoSep + name
}

// SplitGeoKey splits a breakdown key into its place key and the service
// or router name; parts is how many parts the place key has (1 for a
// country, 2 for a region, 3 for a city).
func SplitGeoKey(key string, parts int) (place, name string, ok bool) {
	p := strings.SplitN(key, GeoSep, parts+1)
	if len(p) != parts+1 {
		return "", "", false
	}
	return strings.Join(p[:parts], GeoSep), p[parts], true
}

// cutName keeps a region name to MaxKeyLength bytes.
func cutName(s string) string {
	return keyOf(s)
}

// geoSummaryVersion is the stored form's version; a newer one is refused.
const geoSummaryVersion = 1

type geoSummaryJSON struct {
	Version     int                   `json:"v"`
	Requests    int64                 `json:"r"`
	Unplaced    int64                 `json:"up,omitempty"`
	Lists       map[string]TopK       `json:"d"`
	RegionNames map[string]string     `json:"rn,omitempty"`
	Points      map[string][2]float64 `json:"pt,omitempty"`
}

var geoListNames = []string{"cs", "cr", "re", "ci", "rs", "cis", "cir", "co", "cco", "ul"}

// Encode returns the stored form: JSON, gzip-compressed, since the keys
// repeat a lot.
func (g *GeoSummary) Encode() ([]byte, error) {
	g.prune()
	out := geoSummaryJSON{Version: geoSummaryVersion, Requests: g.Requests, Unplaced: g.Unplaced, Lists: map[string]TopK{},
		RegionNames: g.RegionNames, Points: g.Points}
	for i, l := range g.lists() {
		if len(l.t.Items) > 0 || l.t.Other > 0 {
			out.Lists[geoListNames[i]] = *l.t
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// maxGeoPayload caps a decompressed stored form, so a damaged row cannot
// take the server's memory.
const maxGeoPayload = 64 << 20

// DecodeGeo reads a stored geography summary and checks that it adds up.
func DecodeGeo(b []byte) (*GeoSummary, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("geo summary: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxGeoPayload+1))
	if err != nil {
		return nil, fmt.Errorf("geo summary: %w", err)
	}
	if len(raw) > maxGeoPayload {
		return nil, errors.New("geo summary: stored form is too large")
	}
	var in geoSummaryJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("geo summary: %w", err)
	}
	if in.Version != geoSummaryVersion {
		return nil, fmt.Errorf("geo summary: version %d is not known", in.Version)
	}
	g := &GeoSummary{Requests: in.Requests, Unplaced: in.Unplaced, RegionNames: in.RegionNames, Points: in.Points}
	for i, l := range g.lists() {
		*l.t = in.Lists[geoListNames[i]]
	}
	if err := g.Check(); err != nil {
		return nil, fmt.Errorf("geo summary: %w", err)
	}
	return g, nil
}

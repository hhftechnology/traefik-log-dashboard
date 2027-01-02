package httpapi

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

// Geography drill-down routes (T27.5).
const (
	geographyPlacesRoute    = http.MethodGet + " " + BaseURL + "/geography/places"
	geographyBreakdownRoute = http.MethodGet + " " + BaseURL + "/geography/breakdown"
	geographySpreadRoute    = http.MethodGet + " " + BaseURL + "/geography/spread"
)

// GeoMetricsSource is a MetricsSource that also reads the geography
// breakdown. A source without it answers the drill-down operations with
// 503, as one that has not opened yet.
type GeoMetricsSource interface {
	RunGeo(ctx context.Context, q analytics.GeoQuery) (analytics.GeoResult, error)
}

// runGeo reads the breakdown for a prepared request.
func (h metricsHandlers) runGeo(w http.ResponseWriter, r *http.Request, req metricsRequest, cities bool) (analytics.GeoResult, bool) {
	src, ok := req.src.(GeoMetricsSource)
	if !ok {
		writeUnavailable(w, r, h.log, errGeoNotReady)
		return analytics.GeoResult{}, false
	}
	res, err := src.RunGeo(r.Context(), analytics.GeoQuery{AgentIDs: req.query.AgentIDs, From: req.query.From, To: req.query.To, Cities: cities})
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return res, false
	}
	return res, true
}

type geoError string

func (e geoError) Error() string { return string(e) }

const errGeoNotReady = geoError("the geography breakdown is not ready")

// geoInterval is the interval a breakdown covers: complete when every
// selected agent's breakdown covered all of it without a gap and it has
// settled, and, for an answer about regions or cities, when city
// collection was on for all of it too.
func (h metricsHandlers) geoInterval(res analytics.GeoResult, cities bool) gen.Interval {
	complete := res.Complete && !res.To.Add(analytics.Settle).After(h.clock())
	if cities {
		complete = complete && !res.CitiesSince.IsZero() && !res.CitiesSince.After(res.From)
	}
	g := gen.IntervalGranularity(res.Level)
	return gen.Interval{From: apitime.New(res.From), To: apitime.New(res.To), Complete: complete, Granularity: &g}
}

// geoCollection says since when the answer's lists were collected: for
// regions and cities, since city collection covered the rest of the
// interval, which can be later than the country breakdown.
func geoCollection(res analytics.GeoResult, cities bool) gen.GeoCollection {
	c := gen.GeoCollection{CollectedSince: nullNull[gen.Timestamp]()}
	since := res.CollectedSince
	if cities {
		since = res.CitiesSince
	}
	if !since.IsZero() {
		if since.Before(res.From) {
			since = res.From
		}
		c.CollectedSince = nullable.NewNullableWithValue(apitime.New(since))
	}
	return c
}

// countryTotal is a country's requests in a country list, summed over its
// services or routers: the parent count of the country's regions, which
// also holds requests counted while city collection was off.
func countryTotal(t *analytics.TopK, country string) int64 {
	var n int64
	for k, v := range t.Items {
		if pl, _, ok := analytics.SplitGeoKey(k, 1); ok && pl == country {
			n += v
		}
	}
	return n
}

// parentCounts returns a place's requests (a country's, or with region
// set a region's), how many of them were counted with city collection on,
// and whether either is only a lower bound. kept is what the child list
// kept of the place; neither count is ever below it.
func parentCounts(g *analytics.GeoSummary, list *analytics.TopK, country string, region *string, kept int64) (parent, collected int64, approximate bool) {
	approximate = g.Overflow(list) > 0
	if region != nil {
		// A region's requests are all counted with city collection on.
		n, ok := g.Regions.Items[country+geo.PlaceSep+*region]
		if !ok {
			// The region list dropped the region itself: its cities are
			// all there is, and they may miss some.
			n, approximate = kept, true
		}
		n = max(n, kept)
		return n, n, approximate
	}
	if g.CountriesComplete() && g.CityCountriesComplete() {
		parent, collected = g.Countries.Items[country], g.CityCountries.Items[country]
		return max(parent, kept), max(collected, kept), approximate
	}
	// Rows stored before the country lists existed: the country's count is
	// what its service list kept, and which of it was collected is not
	// known, so the gap counts as not collected.
	parent = max(countryTotal(&g.CountryService, country), kept)
	return parent, kept, true
}

// placeEntry is one place of a list, with its requests.
type placeEntry struct {
	country, region, city string
	requests              int64
}

// placeCount writes an entry with the names and points the summary
// keeps.
func placeCount(g *analytics.GeoSummary, e placeEntry) gen.GeoPlaceCount {
	out := gen.GeoPlaceCount{CountryCode: e.country, Requests: e.requests,
		RegionCode: nullNull[gen.RegionCode](), Region: nullNull[string](), City: nullNull[string](),
		Latitude: nullNull[float32](), Longitude: nullNull[float32]()}
	if e.region != "" {
		out.RegionCode = nullable.NewNullableWithValue(e.region)
		if n := g.RegionNames[e.country+geo.PlaceSep+e.region]; n != "" {
			out.Region = nullable.NewNullableWithValue(cutTo(n, 256))
		}
	}
	if e.city != "" {
		out.City = nullable.NewNullableWithValue(cutTo(e.city, 256))
		key := geo.Place{Country: e.country, RegionCode: e.region, City: e.city}.CityKey()
		if p, ok := g.Points[key]; ok {
			out.Latitude = nullable.NewNullableWithValue(float32(p[0]))
			out.Longitude = nullable.NewNullableWithValue(float32(p[1]))
		}
	}
	return out
}

// topEntries sorts entries largest first, ties by place, and cuts them at
// top; it returns the kept entries and the requests of the rest.
func topEntries(es []placeEntry, top int) ([]placeEntry, int64) {
	slices.SortFunc(es, func(a, b placeEntry) int {
		if c := cmp.Compare(b.requests, a.requests); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.country, b.country), cmp.Compare(a.region, b.region), cmp.Compare(a.city, b.city))
	})
	if len(es) <= top {
		return es, 0
	}
	var rest int64
	for _, e := range es[top:] {
		rest += e.requests
	}
	return es[:top], rest
}

// GetGeographyPlaces serves GET /geography/places.
func (h metricsHandlers) GetGeographyPlaces(w http.ResponseWriter, r *http.Request, p gen.GetGeographyPlacesParams) {
	if p.Region != nil && p.Country == nil {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "region needs country.", map[string]any{"parameter": "region"})
		return
	}
	top, ok := topParam(w, r, p.Top)
	if !ok {
		return
	}
	req, ok := h.prepareFor(w, r, policy.GeographyRead, p.AgentId, p.From, p.To, nil)
	if !ok {
		return
	}
	out := gen.GeographyPlaces{Items: []gen.GeoPlaceCount{}, CountryCode: nullNull[gen.CountryCode](), RegionCode: nullNull[gen.RegionCode](),
		PrivateRequests: nullNull[int64](), UnknownRequests: nullNull[int64](), NotKnownRequests: nullNull[int64](), NotCollectedRequests: nullNull[int64](), OtherRequests: nullNull[int64]()}
	out.Totals.Requests = nullNull[int64]()
	if p.Country == nil {
		// The world: countries from the request summaries, which every
		// installation has.
		res, ok := h.run(w, r, req)
		if !ok {
			return
		}
		out.Interval, out.Level = interval(res), gen.GeographyPlacesLevelCountry
		out.Collection = gen.GeoCollection{CollectedSince: nullNull[gen.Timestamp]()}
		if t := res.Total; t != nil {
			c := geo.AggregateCountries(t.Requests, t.Countries.Items, t.Countries.Other, top)
			out.Totals.Requests = nullable.NewNullableWithValue(c.Requests)
			out.PrivateRequests = nullable.NewNullableWithValue(c.Private)
			out.UnknownRequests = nullable.NewNullableWithValue(c.Unknown)
			out.NotKnownRequests = nullable.NewNullableWithValue(int64(0))
			out.NotCollectedRequests = nullable.NewNullableWithValue(int64(0))
			out.OtherRequests = nullable.NewNullableWithValue(c.Other)
			out.Collection.Approximate = t.Countries.Approximate()
			out.Collection.CollectedSince = nullable.NewNullableWithValue(apitime.New(res.From))
			for _, it := range c.Items {
				out.Items = append(out.Items, placeCount(analytics.NewGeoSummary(), placeEntry{country: it.Code, requests: it.Requests}))
			}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	res, ok := h.runGeo(w, r, req, true)
	if !ok {
		return
	}
	country := *p.Country
	out.Interval, out.CountryCode = h.geoInterval(res, true), nullable.NewNullableWithValue(country)
	out.Level = gen.GeographyPlacesLevelRegion
	list, parts, prefix := (*analytics.TopK)(nil), 2, country+geo.PlaceSep
	if res.Total != nil {
		list = &res.Total.Regions
	}
	if p.Region != nil {
		out.Level, out.RegionCode = gen.GeographyPlacesLevelCity, nullable.NewNullableWithValue(*p.Region)
		parts, prefix = 3, country+geo.PlaceSep+*p.Region+geo.PlaceSep
		if res.Total != nil {
			list = &res.Total.Cities
		}
	}
	g := res.Total
	out.Collection = geoCollection(res, true)
	if g == nil || !g.HasCities() {
		// No region or city was counted in the interval: nothing to say.
		out.Collection.CollectedSince = nullNull[gen.Timestamp]()
		writeJSON(w, http.StatusOK, out)
		return
	}
	shown, c := childCounts(g, list, prefix, parts, country, p.Region, top)
	for _, e := range shown {
		out.Items = append(out.Items, placeCount(g, e))
	}
	out.Totals.Requests = nullable.NewNullableWithValue(c.parent)
	zero := nullable.NewNullableWithValue(int64(0))
	out.PrivateRequests, out.UnknownRequests = zero, zero
	out.NotKnownRequests = nullable.NewNullableWithValue(c.notKnown)
	out.NotCollectedRequests = nullable.NewNullableWithValue(c.notCollected)
	out.OtherRequests = nullable.NewNullableWithValue(c.other)
	out.Collection.Approximate = c.approximate
	writeJSON(w, http.StatusOK, out)
}

// placeCounts are the categories of a places answer below the country
// level; the shown children, notKnown, notCollected and other add up to
// parent.
type placeCounts struct {
	parent, notKnown, notCollected, other int64
	approximate                           bool
}

// childCounts reads a country's regions (or, with region set, a region's
// cities) from list, whose keys under prefix have parts parts, and
// returns the top children and the answer's categories.
func childCounts(g *analytics.GeoSummary, list *analytics.TopK, prefix string, parts int, country string, region *string, top int) ([]placeEntry, placeCounts) {
	// The children the list kept: places, and the requests whose region
	// (or city) the database does not know.
	var es []placeEntry
	var named, keptNotKnown int64
	for k, n := range list.Items {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		c, re, ci, ok := geo.SplitPlaceKey(k)
		if !ok || strings.Count(k, geo.PlaceSep) != parts-1 {
			continue
		}
		if (parts == 2 && re == "") || (parts == 3 && ci == "") {
			keptNotKnown += n
			continue
		}
		named += n
		es = append(es, placeEntry{country: c, region: re, city: ci, requests: n})
	}
	shown, rest := topEntries(es, top)
	// The parent's count is read from a list of its own, never summed
	// from the children kept. Of what the children miss, the requests
	// counted while city collection was off are not collected. The
	// requests whose region or city the database does not know come from
	// a list of their own too, so a capped child list cannot move them
	// into other; what is left are known places the cap dropped.
	parent, collected, approximate := parentCounts(g, list, country, region, named+keptNotKnown)
	unlocatedKey := country
	if region != nil {
		unlocatedKey = country + geo.PlaceSep + *region
	}
	notKnown := min(max(keptNotKnown, g.Unlocated.Items[unlocatedKey]), collected-named)
	return shown, placeCounts{parent: parent, notKnown: notKnown, notCollected: parent - collected,
		other: rest + collected - named - notKnown, approximate: approximate}
}

// breakdownList picks the list a breakdown reads and how many parts its
// place keys have; cities says the list needs city collection.
func breakdownList(g *analytics.GeoSummary, by string, region, city bool) (list *analytics.TopK, parts int, cities bool) {
	switch {
	case city && by == "router":
		return &g.CityRouter, 3, true
	case city:
		return &g.CityService, 3, true
	case region && by == "router":
		return &g.CityRouter, 3, true // summed over the region's cities
	case region:
		return &g.RegionService, 2, true
	case by == "router":
		return &g.CountryRouter, 1, false
	}
	return &g.CountryService, 1, false
}

// GetGeographyBreakdown serves GET /geography/breakdown.
func (h metricsHandlers) GetGeographyBreakdown(w http.ResponseWriter, r *http.Request, p gen.GetGeographyBreakdownParams) {
	if p.City != nil && p.Region == nil {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "city needs region.", map[string]any{"parameter": "city"})
		return
	}
	if !p.By.Valid() {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "by is service or router.", map[string]any{"parameter": "by"})
		return
	}
	top, ok := topParam(w, r, p.Top)
	if !ok {
		return
	}
	req, ok := h.prepareFor(w, r, policy.GeographyRead, p.AgentId, p.From, p.To, nil)
	if !ok {
		return
	}
	needCities := p.Region != nil
	res, ok := h.runGeo(w, r, req, needCities)
	if !ok {
		return
	}
	out := gen.GeographyBreakdown{Interval: h.geoInterval(res, needCities), By: gen.GeographyBreakdownBy(p.By),
		Items: []struct {
			Name     string `json:"name"`
			Requests int64  `json:"requests"`
		}{}, OtherRequests: nullNull[int64](), Collection: geoCollection(res, needCities)}
	out.Place.CountryCode, out.Place.RegionCode, out.Place.City = p.Country, nullNull[gen.RegionCode](), nullNull[string]()
	if p.Region != nil {
		out.Place.RegionCode = nullable.NewNullableWithValue(*p.Region)
	}
	if p.City != nil {
		out.Place.City = nullable.NewNullableWithValue(*p.City)
	}
	out.Totals.Requests = nullNull[int64]()
	g := res.Total
	if g == nil || (needCities && !g.HasCities()) {
		out.Collection.CollectedSince = nullNull[gen.Timestamp]()
		writeJSON(w, http.StatusOK, out)
		return
	}
	list, parts, cities := breakdownList(g, string(p.By), p.Region != nil, p.City != nil)
	// The place part every key must start with.
	place := p.Country
	if p.Region != nil {
		place = p.Country + geo.PlaceSep + *p.Region
	}
	if p.City != nil {
		place = geo.Place{Country: p.Country, RegionCode: *p.Region, City: *p.City}.CityKey()
	}
	sums := map[string]int64{}
	var total int64
	for k, n := range list.Items {
		pl, name, ok := analytics.SplitGeoKey(k, parts)
		if !ok {
			continue
		}
		match := pl == place
		if p.Region != nil && p.City == nil && parts == 3 { // routers summed over the region's cities
			match = strings.HasPrefix(pl, place+geo.PlaceSep)
		}
		if !match {
			continue
		}
		sums[name] += n
		total += n
	}
	names := slices.Collect(func(yield func(string) bool) {
		for k := range sums {
			if !yield(k) {
				return
			}
		}
	})
	slices.SortFunc(names, func(a, b string) int {
		if c := cmp.Compare(sums[b], sums[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	var rest int64
	for i, n := range names {
		if i >= top {
			rest += sums[n]
			continue
		}
		out.Items = append(out.Items, struct {
			Name     string `json:"name"`
			Requests int64  `json:"requests"`
		}{cutTo(n, 256), sums[n]})
	}
	out.Totals.Requests = nullable.NewNullableWithValue(total)
	out.OtherRequests = nullable.NewNullableWithValue(rest)
	overflow := list.Other
	if cities {
		overflow = g.Overflow(list)
	}
	out.Collection.Approximate = overflow > 0
	writeJSON(w, http.StatusOK, out)
}

// GetGeographySpread serves GET /geography/spread.
func (h metricsHandlers) GetGeographySpread(w http.ResponseWriter, r *http.Request, p gen.GetGeographySpreadParams) {
	if (p.Service == nil) == (p.Router == nil) {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "Send service or router, not both.", map[string]any{"parameter": "service"})
		return
	}
	level := gen.GeographySpreadLevelCountry
	if p.Level != nil {
		if !p.Level.Valid() {
			writeError(w, r, http.StatusBadRequest, codeBadRequest, "level is country, region or city.", map[string]any{"parameter": "level"})
			return
		}
		level = gen.GeographySpreadLevel(*p.Level)
	}
	top, ok := topParam(w, r, p.Top)
	if !ok {
		return
	}
	req, ok := h.prepareFor(w, r, policy.GeographyRead, p.AgentId, p.From, p.To, nil)
	if !ok {
		return
	}
	needCities := level != gen.GeographySpreadLevelCountry
	res, ok := h.runGeo(w, r, req, needCities)
	if !ok {
		return
	}
	by, name := "service", ""
	if p.Router != nil {
		by, name = "router", *p.Router
	} else {
		name = *p.Service
	}
	out := gen.GeographySpread{Interval: h.geoInterval(res, needCities), Level: level, Items: []gen.GeoPlaceCount{},
		CountryCode: nullNull[gen.CountryCode](), PrivateRequests: nullNull[int64](), UnknownRequests: nullNull[int64](),
		NotKnownRequests: nullNull[int64](), OtherRequests: nullNull[int64](), Collection: geoCollection(res, needCities)}
	out.Subject.By, out.Subject.Name = gen.GeographySpreadSubjectBy(by), cutTo(name, 256)
	out.Totals.Requests = nullNull[int64]()
	if p.Country != nil {
		out.CountryCode = nullable.NewNullableWithValue(*p.Country)
	}
	g := res.Total
	if g == nil || (needCities && !g.HasCities()) {
		out.Collection.CollectedSince = nullNull[gen.Timestamp]()
		writeJSON(w, http.StatusOK, out)
		return
	}
	// The name as ingestion stored it: cut to MaxKeyLength bytes.
	name = analytics.KeyOf(name)
	// The subject's requests by country, private and unknown included.
	countries := &g.CountryService
	if by == "router" {
		countries = &g.CountryRouter
	}
	var total, private, unknown int64
	byCountry := map[string]int64{}
	for k, n := range countries.Items {
		pl, nm, ok := analytics.SplitGeoKey(k, 1)
		if !ok || nm != name || (p.Country != nil && pl != *p.Country) {
			continue
		}
		total += n
		switch pl {
		case geo.CountryPrivate:
			private += n
		case geo.CountryUnknown:
			unknown += n
		default:
			byCountry[pl] += n
		}
	}
	var es []placeEntry
	var notKnown, placed int64
	approximate := countries.Other > 0
	switch level {
	case gen.GeographySpreadLevelCountry:
		for c, n := range byCountry {
			es = append(es, placeEntry{country: c, requests: n})
		}
	default:
		list, parts := &g.RegionService, 2
		if level == gen.GeographySpreadLevelCity || by == "router" {
			list, parts = &g.CityService, 3
			if by == "router" {
				list = &g.CityRouter
			}
		}
		approximate = approximate || g.Overflow(list) > 0
		sums := map[placeEntry]int64{}
		for k, n := range list.Items {
			pl, nm, ok := analytics.SplitGeoKey(k, parts)
			if !ok || nm != name {
				continue
			}
			c, re, ci, ok := geo.SplitPlaceKey(pl)
			if !ok || (p.Country != nil && c != *p.Country) {
				continue
			}
			placed += n
			if level == gen.GeographySpreadLevelRegion {
				ci = ""
			}
			if re == "" || (level == gen.GeographySpreadLevelCity && ci == "") {
				notKnown += n
				continue
			}
			sums[placeEntry{country: c, region: re, city: ci}] += n
		}
		for e, n := range sums {
			e.requests = n
			es = append(es, e)
		}
	}
	// The country and the place lists are capped apart, so the country
	// list may have dropped the subject, or part of it, while a place list
	// kept it. The rows then set the total, which never falls below them,
	// and the answer is approximate.
	if level != gen.GeographySpreadLevelCountry && placed > total-private-unknown {
		total = private + unknown + placed
		approximate = true
	}
	kept, _ := topEntries(es, top)
	var shown int64
	for _, e := range kept {
		out.Items = append(out.Items, placeCount(g, e))
		shown += e.requests
	}
	out.Totals.Requests = nullable.NewNullableWithValue(total)
	out.PrivateRequests = nullable.NewNullableWithValue(private)
	out.UnknownRequests = nullable.NewNullableWithValue(unknown)
	out.NotKnownRequests = nullable.NewNullableWithValue(notKnown)
	// Other is whatever of the subject's known-country requests no shown
	// row, and no not-known row, holds: places past top, a list's cap, or
	// minutes without city collection.
	out.OtherRequests = nullable.NewNullableWithValue(max(total-private-unknown-notKnown-shown, 0))
	out.Collection.Approximate = approximate
	writeJSON(w, http.StatusOK, out)
}

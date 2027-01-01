package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo/geotest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func fp(v float64) *float64 { return &v }

// drillNetworks is a City file with regions, cities and points.
var drillNetworks = []geotest.PlaceNetwork{
	{CIDR: "192.0.2.0/26", Country: "DE", RegionCode: "BY", Region: "Bavaria", City: "Munich", Latitude: fp(48.137), Longitude: fp(11.575)},
	{CIDR: "192.0.2.64/26", Country: "DE", RegionCode: "BY", Region: "Bavaria", City: "Nuremberg", Latitude: fp(49.452), Longitude: fp(11.077)},
	{CIDR: "192.0.2.128/26", Country: "DE", RegionCode: "BE", Region: "Berlin", City: "Berlin", Latitude: fp(52.52), Longitude: fp(13.405)},
	{CIDR: "192.0.2.192/26", Country: "DE"}, // no region or city
	{CIDR: "198.51.100.0/24", Country: "FR", RegionCode: "IDF", Region: "Île-de-France", City: "Paris"},
}

// drillRecord is one request: client host, service and router.
type drillRecord struct{ host, service string }

var drillRecords = []drillRecord{
	{"192.0.2.1", "web"}, {"192.0.2.2", "web"}, {"192.0.2.3", "api"}, // Munich
	{"192.0.2.65", "web"},                          // Nuremberg
	{"192.0.2.129", "api"}, {"192.0.2.130", "api"}, // Berlin
	{"192.0.2.200", "web"},                         // Germany, no region
	{"198.51.100.9", "web"},                        // Paris
	{"10.0.0.1", "web"},                            // private
	{"203.0.113.5", "api"},                         // unknown
}

type drillSource struct {
	metricsSource
	geo *analytics.GeoService
}

func (d drillSource) RunGeo(ctx context.Context, q analytics.GeoQuery) (analytics.GeoResult, error) {
	return d.geo.Run(ctx, q)
}

// seedDrill ingests drillRecords for a1 through the summary sink with the
// breakdown and cities on, in the 10:00 minute.
func seedDrill(t *testing.T, s store.Store) httpapi.MetricsSource {
	ctx := context.Background()
	for _, id := range []string{"a1", "a2"} {
		if _, err := s.Agents().Create(ctx, store.NewAgent{ID: id, Name: id, URL: "http://" + id + ".test:5000"}); err != nil {
			t.Fatal(err)
		}
	}
	res := geo.New(geo.Options{Path: geotest.WritePlaces(t, t.TempDir(), "GeoLite2-City", drillNetworks...)})
	sk := &sink.Sink{Store: s.Summaries(), Locate: res, Geo: s.GeoSummaries(), GeoCities: func() bool { return true },
		Now: func() time.Time { return metricsStart.Add(time.Minute) }}
	b := &ingest.Batch{AgentID: "a1"}
	for i, r := range drillRecords {
		raw, _ := json.Marshal(map[string]any{"format": "json", "serviceName": r.service, "routerName": "r-" + r.service,
			"clientHost": r.host, "timestamp": metricsStart.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z")})
		b.Records = append(b.Records, ingest.Record{Offset: int64(i + 1), Record: raw})
	}
	n := int64(len(b.Records))
	if err := s.Ingest().Commit(ctx, store.IngestBatch{AgentID: "a1", Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: n, Seq: n}}},
		func(ctx context.Context, tx store.Tx) error { return sk.Apply(ctx, tx, b) }); err != nil {
		t.Fatal(err)
	}
	return drillSource{metricsSource{Service: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps}, agents: s.Agents()},
		&analytics.GeoService{Summaries: s.GeoSummaries()}}
}

func drillPath(op string, agent string, q url.Values) string {
	q.Set("from", "2026-01-02T10:00:00.000Z")
	q.Set("to", "2026-01-02T10:05:00.000Z")
	q.Add("agentId", agent)
	return "/api/v1/geography/" + op + "?" + q.Encode()
}

func getJSON[T any](t *testing.T, x *site, cookies []*http.Cookie, schema, path string, want int) T {
	t.Helper()
	w := x.do(t, http.MethodGet, path, nil, cookies)
	var out T
	if w.Code != want {
		t.Fatalf("%s = %d %s", path, w.Code, w.Body)
	}
	if w.Code == http.StatusOK {
		matchesSchema(t, schema, w.Body.Bytes())
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func n64(t *testing.T, v interface{ Get() (int64, error) }) int64 {
	t.Helper()
	x, err := v.Get()
	if err != nil {
		t.Fatalf("value is null: %v", err)
	}
	return x
}

// TestGeographyDrillDown walks world, country, region and city, the
// breakdown of each, and the reverse spread of a service, checking each
// level adds up to the one above and matches the records.
func TestGeographyDrillDown(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedDrill})
	admin := x.signIn(t, adminName, adminPassword)

	world := getJSON[gen.GeographyPlaces](t, x, admin, "GeographyPlaces", drillPath("places", "a1", url.Values{}), 200)
	if world.Level != "country" || n64(t, &world.Totals.Requests) != 10 || n64(t, &world.PrivateRequests) != 1 ||
		n64(t, &world.UnknownRequests) != 1 || len(world.Items) != 2 || world.Items[0].CountryCode != "DE" || world.Items[0].Requests != 7 {
		t.Fatalf("world = %+v", world)
	}

	de := getJSON[gen.GeographyPlaces](t, x, admin, "GeographyPlaces", drillPath("places", "a1", url.Values{"country": {"DE"}}), 200)
	if de.Level != "region" || n64(t, &de.Totals.Requests) != 7 || n64(t, &de.NotKnownRequests) != 1 || len(de.Items) != 2 ||
		de.Items[0].RegionCode.MustGet() != "BY" || de.Items[0].Requests != 4 || de.Items[0].Region.MustGet() != "Bavaria" ||
		de.Items[1].RegionCode.MustGet() != "BE" || de.Items[1].Requests != 2 || de.Collection.CollectedSince.IsNull() {
		t.Fatalf("Germany = %+v", de)
	}

	by := getJSON[gen.GeographyPlaces](t, x, admin, "GeographyPlaces", drillPath("places", "a1", url.Values{"country": {"DE"}, "region": {"BY"}}), 200)
	if by.Level != "city" || n64(t, &by.Totals.Requests) != 4 || len(by.Items) != 2 || by.Items[0].City.MustGet() != "Munich" ||
		by.Items[0].Requests != 3 || by.Items[0].Latitude.MustGet() != float32(48.14) {
		t.Fatalf("Bavaria = %+v", by)
	}

	bd := getJSON[gen.GeographyBreakdown](t, x, admin, "GeographyBreakdown", drillPath("breakdown", "a1", url.Values{"by": {"service"}, "country": {"DE"}}), 200)
	if n64(t, &bd.Totals.Requests) != 7 || len(bd.Items) != 2 || bd.Items[0].Name != "web" || bd.Items[0].Requests != 4 || bd.Items[1].Requests != 3 {
		t.Fatalf("Germany by service = %+v", bd)
	}
	city := getJSON[gen.GeographyBreakdown](t, x, admin, "GeographyBreakdown",
		drillPath("breakdown", "a1", url.Values{"by": {"router"}, "country": {"DE"}, "region": {"BY"}, "city": {"Munich"}}), 200)
	if n64(t, &city.Totals.Requests) != 3 || city.Items[0].Name != "r-web" || city.Items[0].Requests != 2 {
		t.Fatalf("Munich by router = %+v", city)
	}
	regionRouters := getJSON[gen.GeographyBreakdown](t, x, admin, "GeographyBreakdown",
		drillPath("breakdown", "a1", url.Values{"by": {"router"}, "country": {"DE"}, "region": {"BY"}}), 200)
	if n64(t, &regionRouters.Totals.Requests) != 4 || regionRouters.Items[0].Name != "r-web" || regionRouters.Items[0].Requests != 3 {
		t.Fatalf("Bavaria by router = %+v", regionRouters)
	}

	spread := getJSON[gen.GeographySpread](t, x, admin, "GeographySpread", drillPath("spread", "a1", url.Values{"service": {"web"}}), 200)
	if n64(t, &spread.Totals.Requests) != 6 || n64(t, &spread.PrivateRequests) != 1 || len(spread.Items) != 2 ||
		spread.Items[0].CountryCode != "DE" || spread.Items[0].Requests != 4 || spread.Items[1].CountryCode != "FR" {
		t.Fatalf("web by country = %+v", spread)
	}
	cities := getJSON[gen.GeographySpread](t, x, admin, "GeographySpread", drillPath("spread", "a1", url.Values{"service": {"web"}, "level": {"city"}}), 200)
	var sum int64
	for _, it := range cities.Items {
		sum += it.Requests
	}
	if sum+n64(t, &cities.PrivateRequests)+n64(t, &cities.UnknownRequests)+n64(t, &cities.NotKnownRequests)+n64(t, &cities.OtherRequests) != 6 ||
		n64(t, &cities.NotKnownRequests) != 1 || cities.Items[0].City.MustGet() != "Munich" || cities.Items[0].Requests != 2 {
		t.Fatalf("web by city = %+v", cities)
	}

	// Nothing collected for a2: null counts, never zeros.
	none := getJSON[gen.GeographyPlaces](t, x, admin, "GeographyPlaces", drillPath("places", "a2", url.Values{"country": {"DE"}}), 200)
	if !none.Totals.Requests.IsNull() || !none.Collection.CollectedSince.IsNull() || len(none.Items) != 0 {
		t.Fatalf("a2 = %+v", none)
	}

	for _, bad := range []string{
		drillPath("places", "a1", url.Values{"region": {"BY"}}),
		drillPath("breakdown", "a1", url.Values{"by": {"service"}, "country": {"DE"}, "city": {"Munich"}}),
		drillPath("spread", "a1", url.Values{"service": {"web"}, "router": {"r-web"}}),
		drillPath("spread", "a1", url.Values{}),
	} {
		if w := x.do(t, http.MethodGet, bad, nil, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", bad, w.Code, w.Body)
		}
	}
}

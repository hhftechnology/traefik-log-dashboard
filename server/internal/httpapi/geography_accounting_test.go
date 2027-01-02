package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// wideServices is how many services and routers get two private and two
// unknown requests each: 1,040 country keys per list, past the 1,000-key
// cap, so the country lists drop the smallest keys.
const wideServices = 520

// seedWide ingests, for a1 and a2, two private and two unknown requests to
// each of wideServices services and routers, then one Munich request to
// the last of them: the country lists drop its one-request key, while the
// city lists keep it.
func seedWide(t *testing.T, s store.Store) httpapi.MetricsSource {
	ctx := context.Background()
	res := geo.New(geo.Options{Path: geotest.WritePlaces(t, t.TempDir(), "GeoLite2-City", drillNetworks...)})
	for _, id := range []string{"a1", "a2"} {
		if _, err := s.Agents().Create(ctx, store.NewAgent{ID: id, Name: id, URL: "http://" + id + ".test:5000"}); err != nil {
			t.Fatal(err)
		}
		sk := &sink.Sink{Store: s.Summaries(), Locate: res, Geo: s.GeoSummaries(), GeoCities: func() bool { return true },
			Now: func() time.Time { return metricsStart.Add(time.Minute) }}
		b := &ingest.Batch{AgentID: id}
		add := func(host string, i int) {
			raw, _ := json.Marshal(map[string]any{"format": "json", "serviceName": fmt.Sprintf("svc-%03d", i),
				"routerName": fmt.Sprintf("r-%03d", i), "clientHost": host,
				"timestamp": metricsStart.Add(time.Duration(len(b.Records)%50) * time.Second).Format("2006-01-02T15:04:05.000Z")})
			b.Records = append(b.Records, ingest.Record{Offset: int64(len(b.Records) + 1), Record: raw})
		}
		for i := 1; i <= wideServices; i++ {
			add("10.0.0.1", i)
			add("10.0.0.2", i)
			add("203.0.113.5", i)
			add("203.0.113.6", i)
		}
		add("192.0.2.1", wideServices) // Munich
		n := int64(len(b.Records))
		if err := s.Ingest().Commit(ctx, store.IngestBatch{AgentID: id, Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: n, Seq: n}}},
			func(ctx context.Context, tx store.Tx) error { return sk.Apply(ctx, tx, b) }); err != nil {
			t.Fatal(err)
		}
	}
	return drillSource{metricsSource{Service: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps}, agents: s.Agents()},
		&analytics.GeoService{Summaries: s.GeoSummaries(), Gaps: s.Ingest().Gaps}}
}

// TestGeographySpreadAccounting: past the country lists' cap, a reverse
// spread's total never falls below its rows, every category adds up to
// it, and the answer says it is approximate; for services and routers,
// one agent and two, minute and day rows.
func TestGeographySpreadAccounting(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedWide})
	admin := x.signIn(t, adminName, adminPassword)
	name := fmt.Sprintf("%03d", wideServices)
	ranges := map[string][2]string{
		"minute rows": {"2026-01-02T10:00:00.000Z", "2026-01-02T10:05:00.000Z"},
		"day rows":    {"2026-01-01T00:00:00.000Z", "2026-01-04T00:00:00.000Z"},
	}
	for _, by := range []string{"service", "router"} {
		subject := "svc-" + name
		if by == "router" {
			subject = "r-" + name
		}
		for _, agents := range [][]string{{"a1"}, {"a1", "a2"}} {
			for rname, rg := range ranges {
				for _, level := range []string{"city", "region", "country"} {
					q := url.Values{by: {subject}, "level": {level}, "from": {rg[0]}, "to": {rg[1]}, "agentId": agents}
					sp := getJSON[gen.GeographySpread](t, x, admin, "GeographySpread", "/api/v1/geography/spread?"+q.Encode(), 200)
					label := fmt.Sprintf("%s %s, %d agents, %s, %s", by, subject, len(agents), rname, level)
					var rows int64
					for _, it := range sp.Items {
						rows += it.Requests
					}
					total := n64(t, &sp.Totals.Requests)
					sum := rows + n64(t, &sp.PrivateRequests) + n64(t, &sp.UnknownRequests) + n64(t, &sp.NotKnownRequests) + n64(t, &sp.OtherRequests)
					if rows > total || sum != total {
						t.Errorf("%s: rows %d, categories %d, total %d: %+v", label, rows, sum, total, sp)
					}
					if level != "country" && rows != int64(len(agents)) {
						t.Errorf("%s: Munich rows %d, want %d", label, rows, len(agents))
					}
					if !sp.Collection.Approximate {
						t.Errorf("%s: not marked approximate though the country list dropped keys", label)
					}
				}
			}
		}
	}
}

// seedMixedCities ingests two Bavarian requests for a1: the first while
// city collection is off, the second while it is on.
func seedMixedCities(t *testing.T, s store.Store) httpapi.MetricsSource {
	ctx := context.Background()
	if _, err := s.Agents().Create(ctx, store.NewAgent{ID: "a1", Name: "a1", URL: "http://a1.test:5000"}); err != nil {
		t.Fatal(err)
	}
	res := geo.New(geo.Options{Path: geotest.WritePlaces(t, t.TempDir(), "GeoLite2-City", drillNetworks...)})
	for i, cities := range []bool{false, true} {
		sk := &sink.Sink{Store: s.Summaries(), Locate: res, Geo: s.GeoSummaries(), GeoCities: func() bool { return cities },
			Now: func() time.Time { return metricsStart.Add(time.Minute) }}
		raw, _ := json.Marshal(map[string]any{"format": "json", "serviceName": "web", "routerName": "r-web", "clientHost": "192.0.2.1",
			"timestamp": metricsStart.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z")})
		b := &ingest.Batch{AgentID: "a1", Records: []ingest.Record{{Offset: int64(i + 1), Record: raw}}}
		n := int64(i + 1)
		if err := s.Ingest().Commit(ctx, store.IngestBatch{AgentID: "a1", Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: n, Seq: n}}},
			func(ctx context.Context, tx store.Tx) error { return sk.Apply(ctx, tx, b) }); err != nil {
			t.Fatal(err)
		}
	}
	return drillSource{metricsSource{Service: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps}, agents: s.Agents()},
		&analytics.GeoService{Summaries: s.GeoSummaries(), Gaps: s.Ingest().Gaps}}
}

// TestGeographyPlacesParentTotal: a country's regions keep the country's
// own count as their total; a request counted while city collection was
// off is not collected, never dropped and never not known, the rows add
// up to the total, and city collection says it started after the
// interval did.
func TestGeographyPlacesParentTotal(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedMixedCities})
	admin := x.signIn(t, adminName, adminPassword)
	de := getJSON[gen.GeographyPlaces](t, x, admin, "GeographyPlaces", drillPath("places", "a1", url.Values{"country": {"DE"}}), 200)
	if n64(t, &de.Totals.Requests) != 2 || len(de.Items) != 1 || de.Items[0].Requests != 1 ||
		n64(t, &de.NotKnownRequests) != 0 || n64(t, &de.NotCollectedRequests) != 1 || n64(t, &de.OtherRequests) != 0 {
		t.Fatalf("Germany = %+v", de)
	}
	since, err := de.Collection.CollectedSince.Get()
	if err != nil || !since.After(metricsStart) || de.Interval.Complete {
		t.Fatalf("city collection since %v (%v), complete %v", since, err, de.Interval.Complete)
	}
}

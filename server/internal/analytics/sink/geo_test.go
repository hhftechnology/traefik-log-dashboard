package sink_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// placeLocator names places from a table, by client host.
type placeLocator map[string]geo.Place

func (l placeLocator) CountryKey(host, addr string) string { return l.PlaceOf(host, addr).Country }
func (l placeLocator) PlaceOf(host, _ string) geo.Place {
	if p, ok := l[host]; ok {
		return p
	}
	return geo.Place{Country: geo.CountryUnknown}
}

func geoRecord(at time.Time, host, service string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"format": "json", "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"),
		"routerName": "r-" + service, "serviceName": service, "clientHost": host, "headers": map[string]any{},
	})
	return b
}

// TestGeoBreakdownRows: with the breakdown on, one batch writes the
// request summaries and, in their own rows, the places by service and
// router; the minute rows keep countries only, the hour and day rows keep
// cities too, every level adds up to the same requests, and the request
// summaries are unchanged.
func TestGeoBreakdownRows(t *testing.T) {
	loc := placeLocator{
		"munich": {Country: "DE", RegionCode: "BY", Region: "Bavaria", City: "Munich", Latitude: ptr(48.14), Longitude: ptr(11.58)},
		"paris":  {Country: "FR", RegionCode: "IDF", City: "Paris"},
		"lan":    {Country: geo.CountryPrivate},
	}
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		h.sink.Locate = loc
		h.sink.Geo = s.GeoSummaries()
		h.sink.GeoCities = func() bool { return true }
		var recs []json.RawMessage
		for i := range 6 {
			at := t0.Add(time.Duration(i) * time.Minute) // crosses the hour and the day
			recs = append(recs, geoRecord(at, "munich", "web"), geoRecord(at, "paris", "api"), geoRecord(at, "lan", "web"))
		}
		if err := h.commit(t, "a1", recs); err != nil {
			t.Fatal(err)
		}
		for _, level := range store.Levels {
			rows, err := s.GeoSummaries().Range(context.Background(), level, []string{"a1"}, t0.Add(-48*time.Hour), t0.Add(48*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			total := analytics.NewGeoSummary()
			for _, r := range rows {
				g, err := analytics.DecodeGeo(r.Payload)
				if err != nil || g.Requests != r.Requests {
					t.Fatalf("%s row: %v", level, err)
				}
				total.Merge(g)
			}
			if total.Requests != 18 || total.CountryService.Items["DE|web"] != 6 || total.CountryService.Items["private|web"] != 6 ||
				total.CountryRouter.Items["FR|r-api"] != 6 {
				t.Fatalf("%s totals %+v", level, total.CountryService)
			}
			switch level {
			case store.LevelMinute:
				if total.HasCities() {
					t.Fatalf("minute rows keep cities: %v", total.Cities.Items)
				}
			default:
				if total.Cities.Items["DE|BY|Munich"] != 6 || total.CityService.Items["FR|IDF|Paris|api"] != 6 ||
					total.Cities.Other != 6 || total.Points["DE|BY|Munich"] != [2]float64{48.14, 11.58} {
					t.Fatalf("%s cities %+v points %v", level, total.Cities, total.Points)
				}
			}
		}
		if got := levelTotals(t, h, store.LevelHour, "a1"); got.Requests != 18 {
			t.Fatalf("request summaries count %d", got.Requests)
		}
		spans, err := s.GeoSummaries().Coverage(context.Background(), []string{"a1"}, t0.Add(-time.Hour), t0.Add(time.Hour))
		if err != nil || len(spans) != 1 {
			t.Fatalf("geo coverage %v %v", spans, err)
		}
		// Replaying the same batch counts nothing twice.
		h.off["a1"], h.seq["a1"] = 0, 0
		if err := h.commit(t, "a1", recs); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("replay: %v, want a conflict", err)
		}
		rows, err := s.GeoSummaries().Range(context.Background(), store.LevelDay, []string{"a1"}, t0.Add(-48*time.Hour), t0.Add(48*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		for _, r := range rows {
			n += r.Requests
		}
		if n != 18 {
			t.Fatalf("after replay the day rows count %d", n)
		}
	})
}

// TestGeoBreakdownOff: without Geo nothing is written to the geography
// tables.
func TestGeoBreakdownOff(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		h.sink.Locate = placeLocator{}
		if err := h.commit(t, "a1", []json.RawMessage{geoRecord(t0, "x", "web")}); err != nil {
			t.Fatal(err)
		}
		rows, err := s.GeoSummaries().Range(context.Background(), store.LevelHour, []string{"a1"}, t0.Add(-48*time.Hour), t0.Add(48*time.Hour))
		if err != nil || len(rows) != 0 {
			t.Fatalf("geo rows %d %v", len(rows), err)
		}
	})
}

func ptr(v float64) *float64 { return &v }

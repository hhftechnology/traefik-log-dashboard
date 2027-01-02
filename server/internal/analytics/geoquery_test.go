package analytics

import (
	"context"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// fakeGeoRows holds one geography row per hour and per day, each counting
// one request per hour it covers, and records which ranges were read.
type fakeGeoRows struct {
	store.Summaries
	reads []string
	spans []store.CoverageSpan
	// partial makes every row count cities for half its requests only.
	partial bool
}

func (f *fakeGeoRows) Range(_ context.Context, level store.SummaryLevel, _ []string, from, to time.Time) ([]store.SummaryRow, error) {
	f.reads = append(f.reads, string(level)+" "+from.Format("02T15")+"-"+to.Format("02T15"))
	w := level.Width()
	var out []store.SummaryRow
	for at := from; at.Before(to); at = at.Add(w) {
		g := NewGeoSummary()
		n := int64(w / time.Hour)
		if n == 0 {
			n = 1
		}
		g.Requests = n
		g.CountryService.Items = map[string]int64{"DE|web": n}
		g.CountryRouter.Items = map[string]int64{"DE|r-web": n}
		if f.partial { // twice the requests, half of them counted by city
			half := n
			g.Requests = 2 * n
			g.CountryService.Items["DE|web"] = 2 * n
			g.CountryRouter.Items["DE|r-web"] = 2 * n
			g.Regions.Items = map[string]int64{"DE|BY": half}
			g.Cities.Items = map[string]int64{"DE|BY|Munich": half}
			g.RegionService.Items = map[string]int64{"DE|BY|web": half}
			g.CityService.Items = map[string]int64{"DE|BY|Munich|web": half}
			g.CityRouter.Items = map[string]int64{"DE|BY|Munich|r-web": half}
		}
		raw, err := g.Encode()
		if err != nil {
			return nil, err
		}
		out = append(out, store.SummaryRow{AgentID: "a1", Level: level, Start: at, Requests: n, Payload: raw})
	}
	return out, nil
}

func (f *fakeGeoRows) Coverage(context.Context, []string, time.Time, time.Time) ([]store.CoverageSpan, error) {
	return f.spans, nil
}

// TestGeoRunReadsWholeDaysFromDayRows: a long interval at the hour level
// reads its whole days from day rows and only the edges from hour rows,
// counting every hour once.
func TestGeoRunReadsWholeDaysFromDayRows(t *testing.T) {
	f := &fakeGeoRows{}
	s := &GeoService{Summaries: f}
	from := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 9, 14, 0, 0, 0, time.UTC) // 7 days and 4 hours
	res, err := s.Run(context.Background(), GeoQuery{From: from, To: to, Cities: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Level != store.LevelHour || !res.From.Equal(from) || !res.To.Equal(to) {
		t.Fatalf("level %s from %s to %s", res.Level, res.From, res.To)
	}
	want := []string{"day 03T00-09T00", "hour 02T10-03T00", "hour 09T00-09T14"}
	if len(f.reads) != len(want) {
		t.Fatalf("reads = %v", f.reads)
	}
	for i := range want {
		if f.reads[i] != want[i] {
			t.Fatalf("reads = %v, want %v", f.reads, want)
		}
	}
	if hours := int64(to.Sub(from) / time.Hour); res.Total.Requests != hours || res.Total.CountryService.Items["DE|web"] != hours {
		t.Fatalf("requests = %d, want %d", res.Total.Requests, hours)
	}

	// A short interval reads hour rows only.
	f.reads = nil
	if _, err := s.Run(context.Background(), GeoQuery{From: from, To: from.Add(6 * time.Hour), Cities: true}); err != nil {
		t.Fatal(err)
	}
	if len(f.reads) != 1 || f.reads[0] != "hour 02T10-02T16" {
		t.Fatalf("reads = %v", f.reads)
	}
}

// TestGeoRunCompleteNeedsEveryAgent: the interval is complete only when
// every selected agent's coverage spans all of it without a hole and no
// ingest gap overlaps it; one agent's rows never make it complete.
func TestGeoRunCompleteNeedsEveryAgent(t *testing.T) {
	from := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	whole := func(id string) store.CoverageSpan {
		return store.CoverageSpan{AgentID: id, From: from.Add(-time.Minute), To: to.Add(time.Minute)}
	}
	var gaps map[string][]store.IngestGap
	run := func(agents []string, spans ...store.CoverageSpan) GeoResult {
		t.Helper()
		s := &GeoService{Summaries: &fakeGeoRows{spans: spans},
			Gaps: func(_ context.Context, id string) ([]store.IngestGap, error) { return gaps[id], nil }}
		res, err := s.Run(context.Background(), GeoQuery{AgentIDs: agents, From: from, To: to})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := run([]string{"a1"}, whole("a1")); !res.Complete {
		t.Fatal("one covered agent is not complete")
	}
	// A second agent with no coverage: the first agent's rows reach the
	// start, but the interval is not complete (the live finding).
	if res := run([]string{"a1", "a2"}, whole("a1")); res.Complete || !res.CollectedSince.Equal(from) {
		t.Fatalf("a2 without coverage: complete %v since %s", res.Complete, res.CollectedSince)
	}
	// A hole inside the interval.
	holed := []store.CoverageSpan{{AgentID: "a1", From: from.Add(-time.Minute), To: from.Add(20 * time.Minute)},
		{AgentID: "a1", From: from.Add(30 * time.Minute), To: to.Add(time.Minute)}}
	if res := run([]string{"a1"}, holed...); res.Complete {
		t.Fatal("coverage with a hole is complete")
	}
	// Coverage that starts late.
	if res := run([]string{"a1"}, store.CoverageSpan{AgentID: "a1", From: from.Add(5 * time.Minute), To: to.Add(time.Minute)}); res.Complete {
		t.Fatal("coverage starting after the interval is complete")
	}
	// A recorded ingest gap.
	gaps = map[string][]store.IngestGap{"a2": {{FirstAt: from.Add(10 * time.Minute), LastAt: from.Add(11 * time.Minute)}}}
	if res := run([]string{"a1", "a2"}, whole("a1"), whole("a2")); res.Complete {
		t.Fatal("an ingest gap left the interval complete")
	}
	gaps = nil
	if res := run([]string{"a1", "a2"}, whole("a1"), whole("a2")); !res.Complete {
		t.Fatal("two covered agents are not complete")
	}
	if res := run(nil, whole("a1")); res.Complete {
		t.Fatal("no agents is complete")
	}
}

// TestGeoRunCitiesSince: rows that counted only part of their requests by
// region and city move the city collection start past them, apart from
// the country breakdown's.
func TestGeoRunCitiesSince(t *testing.T) {
	from := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	s := &GeoService{Summaries: &fakeGeoRows{partial: true}}
	res, err := s.Run(context.Background(), GeoQuery{AgentIDs: []string{"a1"}, From: from, To: from.Add(3 * time.Hour), Cities: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.CollectedSince.Equal(from) || !res.CitiesSince.Equal(from.Add(3*time.Hour)) {
		t.Fatalf("collected since %s, cities since %s", res.CollectedSince, res.CitiesSince)
	}
	full := &GeoService{Summaries: &fakeGeoRows{}}
	res, err = full.Run(context.Background(), GeoQuery{AgentIDs: []string{"a1"}, From: from, To: from.Add(3 * time.Hour), Cities: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.CitiesSince.IsZero() {
		t.Fatalf("no city counted, cities since %s", res.CitiesSince)
	}
}

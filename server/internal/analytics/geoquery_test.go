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
		raw, err := g.Encode()
		if err != nil {
			return nil, err
		}
		out = append(out, store.SummaryRow{AgentID: "a1", Level: level, Start: at, Requests: n, Payload: raw})
	}
	return out, nil
}

func (f *fakeGeoRows) Coverage(context.Context, []string, time.Time, time.Time) ([]store.CoverageSpan, error) {
	return nil, nil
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

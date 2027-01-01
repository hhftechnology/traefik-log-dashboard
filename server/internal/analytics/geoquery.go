package analytics

import (
	"context"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// GeoQuery asks for the geography breakdown of agents over [From, To).
type GeoQuery struct {
	AgentIDs []string
	From, To time.Time
	// Cities reads at least the hour level, since minute rows keep no
	// regions or cities (decision G3).
	Cities bool
}

// GeoResult is the geography breakdown merged over an interval.
type GeoResult struct {
	// From and To are the query's bounds widened to whole rows of Level.
	From, To time.Time
	Level    store.SummaryLevel
	// Total merges every row; nil when no row and no coverage was found:
	// nothing was collected.
	Total *GeoSummary
	// CollectedSince is the start of the first stretch in the interval for
	// which the breakdown was collected; zero when none was.
	CollectedSince time.Time
}

// GeoService answers geography breakdown queries from their own rows.
type GeoService struct {
	Summaries store.Summaries
	Now       func() time.Time
	Retention func(ctx context.Context) (Retention, error)
}

// Run merges the rows of the level the interval needs. It picks the level
// the request summaries would pick for the interval's default bucket,
// widened to hour for cities and past a pruned level's retention.
func (s *GeoService) Run(ctx context.Context, q GeoQuery) (GeoResult, error) {
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	w := DefaultBucket(q.From, q.To)
	level := LevelFor(w)
	if q.Cities && level == store.LevelMinute {
		level = store.LevelHour
	}
	if s.Retention != nil {
		r, err := s.Retention(ctx)
		if err != nil {
			return GeoResult{}, err
		}
		for Floor(q.From, level.Width()).Before(r.Cutoff(level, now)) {
			wider, ok := level.Wider()
			if !ok {
				break
			}
			level = wider
		}
	}
	lw := level.Width()
	from, to := Floor(q.From, lw), Floor(q.To.Add(-time.Millisecond), lw).Add(lw)
	if !to.After(from) {
		to = from.Add(lw)
	}
	rows, err := s.rows(ctx, level, q.AgentIDs, from, to)
	if err != nil {
		return GeoResult{}, err
	}
	spans, err := s.Summaries.Coverage(ctx, q.AgentIDs, from, to)
	if err != nil {
		return GeoResult{}, err
	}
	res := GeoResult{From: from, To: to, Level: level}
	for _, r := range rows {
		g, err := DecodeGeo(r.Payload)
		if err != nil {
			return GeoResult{}, fmt.Errorf("%s geography summary of %s at %s: %w", r.Level, r.AgentID, r.Start.Format(time.RFC3339), err)
		}
		if res.Total == nil {
			res.Total = NewGeoSummary()
		}
		res.Total.Add(g)
		if res.CollectedSince.IsZero() || r.Start.Before(res.CollectedSince) {
			res.CollectedSince = r.Start
		}
	}
	if res.Total != nil {
		res.Total.Trim()
	}
	for _, sp := range spans {
		at := sp.From
		if at.Before(from) {
			at = from
		}
		if res.CollectedSince.IsZero() || at.Before(res.CollectedSince) {
			res.CollectedSince = at
		}
	}
	if res.Total == nil && !res.CollectedSince.IsZero() {
		res.Total = NewGeoSummary() // collecting, and no request came
	}
	return res, nil
}

// mixFrom is the shortest hour-level interval read as day rows in the
// middle and hour rows at the edges.
const mixFrom = 48 * time.Hour

// rows reads the rows of [from, to). A long interval at the hour level
// reads the whole days inside it from the day rows and only its edges from
// hour rows: the sink writes every level from the same records in one
// transaction, so a day row always holds its hours, and a month is then
// about 30 day rows and 48 hour rows instead of 720 hour rows (T27.9).
func (s *GeoService) rows(ctx context.Context, level store.SummaryLevel, agents []string, from, to time.Time) ([]store.SummaryRow, error) {
	day := store.LevelDay.Width()
	dFrom, dTo := Floor(from.Add(day-time.Nanosecond), day), Floor(to, day)
	if level != store.LevelHour || to.Sub(from) < mixFrom || !dTo.After(dFrom) {
		return s.Summaries.Range(ctx, level, agents, from, to)
	}
	days, err := s.Summaries.Range(ctx, store.LevelDay, agents, dFrom, dTo)
	if err != nil {
		return nil, err
	}
	rows := days
	for _, edge := range [][2]time.Time{{from, dFrom}, {dTo, to}} {
		if !edge[1].After(edge[0]) {
			continue
		}
		hours, err := s.Summaries.Range(ctx, store.LevelHour, agents, edge[0], edge[1])
		if err != nil {
			return nil, err
		}
		rows = append(rows, hours...)
	}
	return rows, nil
}

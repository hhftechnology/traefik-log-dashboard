package analytics

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Bucket widths a query may ask for, narrowest first.
var BucketWidths = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 24 * time.Hour}

// MaxDefaultBuckets is the most buckets the default width gives.
const MaxDefaultBuckets = 500

// MaxBuckets is the most buckets a query may ask for with an explicit
// width.
const MaxBuckets = 10_000

// Settle is how long after a bucket ends ingestion must have kept running
// before the bucket counts as complete, for records still on their way.
const Settle = 10 * time.Second

// ErrTooManyBuckets means the interval holds more buckets of the asked
// width than MaxBuckets.
var ErrTooManyBuckets = errors.New("analytics: too many buckets")

// Query asks for the summaries of agents over [From, To).
type Query struct {
	AgentIDs []string
	From, To time.Time
	// Bucket is the series width; zero picks DefaultBucket.
	Bucket time.Duration
}

// Bucketed is one bucket of a result.
type Bucketed struct {
	Start time.Time
	// Summary is nil when the bucket is missing: no selected agent was
	// ingesting during it and no record of it is stored. An empty summary
	// is a real zero.
	Summary  *Summary
	Complete bool
}

// Result is the answer to a Query.
type Result struct {
	// From and To are the query's bounds widened to whole buckets.
	From, To time.Time
	Bucket   time.Duration
	// Level is the stored level the buckets were read from. It is wider
	// than the bucket width asks for when the interval starts before the
	// narrower level's retention, and Bucket is then that level's width.
	Level   store.SummaryLevel
	Buckets []Bucketed
	// Total merges every bucket; nil when every bucket is missing.
	Total    *Summary
	Complete bool
}

// Gaps returns an agent's recorded ingest gaps.
type Gaps func(ctx context.Context, agentID string) ([]store.IngestGap, error)

// Service answers queries from stored summaries.
type Service struct {
	Summaries store.Summaries
	Gaps      Gaps
	Now       func() time.Time
	// Retention, when set, makes an interval that starts before a level's
	// cutoff read the next wider level; nil reads LevelFor's level.
	Retention func(ctx context.Context) (Retention, error)
}

// DefaultBucket is the narrowest width that splits [from, to) into at
// most MaxDefaultBuckets buckets.
func DefaultBucket(from, to time.Time) time.Duration {
	span := to.Sub(from)
	for _, w := range BucketWidths {
		if span <= w*MaxDefaultBuckets {
			return w
		}
	}
	return BucketWidths[len(BucketWidths)-1]
}

// LevelFor is the widest stored level whose rows fit evenly into buckets
// of width w.
func LevelFor(w time.Duration) store.SummaryLevel {
	level := store.LevelMinute
	for _, l := range store.Levels {
		if w%l.Width() == 0 {
			level = l
		}
	}
	return level
}

// Run reads the summaries the query covers. Missing and zero stay
// distinct: a bucket no agent was ingesting during has a nil summary, and
// a bucket that overlaps an ingest gap, has not settled or was only
// partly covered is not complete.
func (s *Service) Run(ctx context.Context, q Query) (Result, error) {
	w := q.Bucket
	if w == 0 {
		w = DefaultBucket(q.From, q.To)
	}
	if !slices.Contains(BucketWidths, w) {
		return Result{}, fmt.Errorf("analytics: bucket width %s is not offered", w)
	}
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now().UTC()
	}
	level := LevelFor(w)
	if s.Retention != nil {
		r, err := s.Retention(ctx)
		if err != nil {
			return Result{}, err
		}
		// Older data is read from the widest level still holding it, so a
		// pruned minute reads as its hour, never as a zero or a gap.
		for Floor(q.From, w).Before(r.Cutoff(level, now)) {
			wider, ok := level.Wider()
			if !ok {
				break
			}
			level = wider
			w = max(w, level.Width())
		}
	}
	from, to := Floor(q.From, w), Floor(q.To.Add(-time.Millisecond), w).Add(w)
	if !to.After(from) {
		to = from.Add(w)
	}
	n := int(to.Sub(from) / w)
	if n > MaxBuckets {
		return Result{}, ErrTooManyBuckets
	}
	rows, err := s.Summaries.Range(ctx, level, q.AgentIDs, from, to)
	if err != nil {
		return Result{}, err
	}
	spans, err := s.Summaries.Coverage(ctx, q.AgentIDs, from, to)
	if err != nil {
		return Result{}, err
	}
	gaps := map[string][]store.IngestGap{}
	for _, id := range q.AgentIDs {
		if gaps[id], err = s.Gaps(ctx, id); err != nil {
			return Result{}, err
		}
	}
	res := Result{From: from, To: to, Bucket: w, Level: level, Buckets: make([]Bucketed, n), Complete: true}
	for i := range res.Buckets {
		res.Buckets[i] = Bucketed{Start: from.Add(time.Duration(i) * w), Complete: true}
	}
	// present[i][agent] marks an agent with a row or coverage in bucket i.
	present := make([]map[string]bool, n)
	for i := range present {
		present[i] = map[string]bool{}
	}
	for _, r := range rows {
		i := int(r.Start.Sub(from) / w)
		sum, err := Decode(r.Payload)
		if err != nil {
			return Result{}, fmt.Errorf("%s summary of %s at %s: %w", r.Level, r.AgentID, r.Start.Format(time.RFC3339), err)
		}
		b := &res.Buckets[i]
		if b.Summary == nil {
			b.Summary = NewSummary()
		}
		b.Summary.Merge(sum)
		present[i][r.AgentID] = true
	}
	byAgent := map[string][]store.CoverageSpan{}
	for _, sp := range spans {
		byAgent[sp.AgentID] = append(byAgent[sp.AgentID], sp)
	}
	for i := range res.Buckets {
		b := &res.Buckets[i]
		start, end := b.Start, b.Start.Add(w)
		for _, id := range q.AgentIDs {
			if overlaps(byAgent[id], start, end) {
				present[i][id] = true
			}
			if !covers(byAgent[id], start, end.Add(Settle)) || hasGap(gaps[id], start, end) {
				b.Complete = false
			}
		}
		if end.Add(Settle).After(now) {
			b.Complete = false
		}
		if len(present[i]) > 0 && b.Summary == nil {
			b.Summary = NewSummary() // ingesting, and no request came
		}
		if b.Summary != nil {
			if res.Total == nil {
				res.Total = NewSummary()
			}
			res.Total.Merge(b.Summary)
		}
		res.Complete = res.Complete && b.Complete
	}
	return res, nil
}

// overlaps reports whether any span touches [start, end).
func overlaps(spans []store.CoverageSpan, start, end time.Time) bool {
	for _, sp := range spans {
		if !sp.To.Before(start) && sp.From.Before(end) {
			return true
		}
	}
	return false
}

// covers reports whether the spans, sorted by start, cover [start, end]
// without a hole.
func covers(spans []store.CoverageSpan, start, end time.Time) bool {
	at := start
	for _, sp := range spans {
		if sp.From.After(at) {
			return false
		}
		if sp.To.After(at) {
			at = sp.To
		}
		if !at.Before(end) {
			return true
		}
	}
	return false
}

// hasGap reports whether a recorded gap overlaps [start, end).
func hasGap(gaps []store.IngestGap, start, end time.Time) bool {
	for _, g := range gaps {
		if !g.LastAt.Before(start) && g.FirstAt.Before(end) {
			return true
		}
	}
	return false
}

// Floor returns the start of the bucket of width d that holds t, counted
// from the Unix epoch in UTC, so days start at midnight UTC.
func Floor(t time.Time, d time.Duration) time.Time {
	ms, w := t.UnixMilli(), d.Milliseconds()
	f := ms - ms%w
	if ms%w < 0 {
		f -= w
	}
	return time.UnixMilli(f).UTC()
}

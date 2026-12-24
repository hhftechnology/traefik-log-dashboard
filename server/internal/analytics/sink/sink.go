// Package sink writes ingest batches into the analytics summaries and
// records when ingestion was running, so reads can tell missing input
// from a quiet zero.
package sink

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// CoverageJoin is how far apart two signs of running ingestion may be and
// still count as one stretch of coverage. It is three heartbeats, so one
// late heartbeat does not open a hole.
const CoverageJoin = 3 * HeartbeatEvery

// Sink writes each ingest batch into the summaries, inside the batch's
// transaction. A batch's records are added to their minute rows and, in
// the same transaction, to the hour and day rows those minutes belong to,
// so every level holds exactly the records committed so far, late ones
// included, and replayed records never count twice (the batch's progress
// commits with them).
type Sink struct {
	Store store.Summaries
	// Now is the clock; nil is time.Now. Records without a timestamp are
	// filed under the minute they are ingested in.
	Now func() time.Time
	// Locate gives each record's country from its client address when it
	// is read, so summaries keep the country and never the address. Nil
	// counts every request under analytics.Unknown. A country is worked
	// out once, at ingestion: a later database never rewrites stored
	// summaries.
	Locate analytics.Locator
}

// Name names the sink in ingest errors.
func (s *Sink) Name() string { return "summaries" }

// Apply adds the batch's records to the agent's summaries and records
// that ingestion is running.
func (s *Sink) Apply(ctx context.Context, tx store.Tx, b *ingest.Batch) error {
	now := s.now()
	minutes := SummarizeWith(b.Records, now, s.Locate)
	for _, level := range store.Levels {
		buckets := rollUp(minutes, level)
		for _, start := range slices.SortedFunc(maps.Keys(buckets), time.Time.Compare) {
			if err := s.Store.MergeTx(ctx, tx, level, b.AgentID, start, mergeInto(buckets[start])); err != nil {
				return fmt.Errorf("%s summary at %s: %w", level, start.Format(time.RFC3339), err)
			}
		}
	}
	return s.Store.CoverTx(ctx, tx, b.AgentID, now, CoverageJoin)
}

func (s *Sink) now() time.Time {
	if s.Now == nil {
		return time.Now().UTC()
	}
	return s.Now().UTC()
}

// Summarize adds records into one summary per minute, by the minute's
// start. A record that cannot be read counts as Unreadable in the minute
// it was ingested in, never as a request.
func Summarize(records []ingest.Record, now time.Time) map[time.Time]*analytics.Summary {
	return SummarizeWith(records, now, nil)
}

// SummarizeWith is Summarize with each record's country from loc.
func SummarizeWith(records []ingest.Record, now time.Time, loc analytics.Locator) map[time.Time]*analytics.Summary {
	out := map[time.Time]*analytics.Summary{}
	at := func(t time.Time) *analytics.Summary {
		m := analytics.Floor(t, time.Minute)
		if out[m] == nil {
			out[m] = analytics.NewSummary()
		}
		return out[m]
	}
	for _, r := range records {
		rec, err := analytics.ParseRecordWith(r.Record, loc)
		switch {
		case err != nil:
			at(now).Unreadable++
		case rec.HasTime:
			at(rec.Time).Add(rec)
		default:
			at(now).Add(rec)
		}
	}
	return out
}

// rollUp merges minute summaries into the buckets of level.
func rollUp(minutes map[time.Time]*analytics.Summary, level store.SummaryLevel) map[time.Time]*analytics.Summary {
	out := map[time.Time]*analytics.Summary{}
	for _, m := range slices.SortedFunc(maps.Keys(minutes), time.Time.Compare) {
		start := analytics.Floor(m, level.Width())
		if out[start] == nil {
			out[start] = analytics.NewSummary()
		}
		out[start].Merge(minutes[m])
	}
	return out
}

// mergeInto adds delta to a stored payload.
func mergeInto(delta *analytics.Summary) store.MergeFunc {
	return func(old []byte) ([]byte, int64, error) {
		cur := analytics.NewSummary()
		if old != nil {
			var err error
			if cur, err = analytics.Decode(old); err != nil {
				return nil, 0, err
			}
		}
		cur.Merge(delta)
		payload, err := cur.Encode()
		return payload, cur.Requests, err
	}
}

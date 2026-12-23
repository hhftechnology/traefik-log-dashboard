package sink_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

const installID = "0123456789abcdef0123456789abcdef"

// eachEngine runs fn on a new SQLite store and a new PostgreSQL store.
func eachEngine(t *testing.T, fn func(t *testing.T, s store.Store)) {
	t.Run("sqlite", func(t *testing.T) {
		s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: t.TempDir(), InstallID: installID})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		fn(t, s)
	})
	t.Run("postgres", func(t *testing.T) {
		s, err := postgres.Open(context.Background(), postgres.Options{
			URL: pgtest.DSN(t), Schema: pgtest.Schema(t), Dir: t.TempDir(), InstallID: installID,
			MaxConns: 8, StartupTimeout: 30 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		fn(t, s)
	})
}

var t0 = time.Date(2026, 1, 2, 23, 58, 0, 0, time.UTC)

// clock is a settable test clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time)     { c.mu.Lock(); c.t = t; c.mu.Unlock() }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// harness commits batches through the sink the way the pipeline does:
// the sink's rows and the batch's progress in one transaction.
type harness struct {
	s     store.Store
	sink  *sink.Sink
	clock *clock
	off   map[string]int64
	seq   map[string]int64
}

func newHarness(s store.Store) *harness {
	c := &clock{t: t0}
	return &harness{s: s, sink: &sink.Sink{Store: s.Summaries(), Now: c.Now}, clock: c, off: map[string]int64{}, seq: map[string]int64{}}
}

func record(at time.Time, service string, status int, durMs int64) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"format": "json", "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"), "requestHost": "example.test",
		"requestPath": "/x", "downstreamStatus": status, "durationMs": durMs, "originDurationMs": durMs,
		"downstreamContentBytes": 100, "requestContentBytes": 10, "entryPointName": "web",
		"routerName": "r-" + service, "serviceName": service, "headers": map[string]any{},
	})
	return b
}

// commit ingests records for agent with the next offsets, plus gaps.
func (h *harness) commit(t *testing.T, agent string, recs []json.RawMessage, gaps ...store.IngestGap) error {
	t.Helper()
	b := &ingest.Batch{AgentID: agent, Gaps: gaps}
	off, seq := h.off[agent], h.seq[agent]
	for _, r := range recs {
		off += 100
		seq++
		b.Records = append(b.Records, ingest.Record{Offset: off, Record: r})
	}
	sb := store.IngestBatch{AgentID: agent, Gaps: gaps}
	if len(recs) > 0 {
		sb.Progress = []store.IngestProgress{{Source: "access", Generation: 1, Offset: off, Seq: seq}}
	}
	err := h.s.Ingest().Commit(context.Background(), sb, func(ctx context.Context, tx store.Tx) error {
		return h.sink.Apply(ctx, tx, b)
	})
	if err == nil {
		h.off[agent], h.seq[agent] = off, seq
	}
	return err
}

func (h *harness) rows(t *testing.T, level store.SummaryLevel, agents ...string) []store.SummaryRow {
	t.Helper()
	rows, err := h.s.Summaries().Range(context.Background(), level, agents, t0.Add(-72*time.Hour), t0.Add(72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func decode(t *testing.T, r store.SummaryRow) *analytics.Summary {
	t.Helper()
	s, err := analytics.Decode(r.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if s.Requests != r.Requests {
		t.Fatalf("row requests %d, payload %d", r.Requests, s.Requests)
	}
	return s
}

// levelTotals merges every row of a level.
func levelTotals(t *testing.T, h *harness, level store.SummaryLevel, agents ...string) *analytics.Summary {
	total := analytics.NewSummary()
	for _, r := range h.rows(t, level, agents...) {
		total.Merge(decode(t, r))
	}
	return total
}

func sameCounts(a, b *analytics.Summary) error {
	switch {
	case a.Requests != b.Requests || a.Status != b.Status:
		return fmt.Errorf("requests %d %v vs %d %v", a.Requests, a.Status, b.Requests, b.Status)
	case a.Latency.Count != b.Latency.Count || a.Latency.Sum != b.Latency.Sum:
		return fmt.Errorf("latency %d/%d vs %d/%d", a.Latency.Count, a.Latency.Sum, b.Latency.Count, b.Latency.Sum)
	case a.ResponseBytes != b.ResponseBytes || a.Services.Total() != b.Services.Total():
		return errors.New("bytes or service totals differ")
	}
	for _, q := range []float64{0.5, 0.95, 0.99} {
		x, _ := a.Latency.Quantile(q)
		y, _ := b.Latency.Quantile(q)
		if x != y {
			return fmt.Errorf("p%.0f %v vs %v", q*100, x, y)
		}
	}
	return nil
}

// TestRollupCountsEqual: records across an hour and a day boundary,
// committed in several batches, add up to the same counts and percentiles
// at the minute, hour and day levels.
func TestRollupCountsEqual(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		total := 0
		for b := range 6 {
			var recs []json.RawMessage
			for i := range 150 {
				at := t0.Add(time.Duration(b*150+i) * 3 * time.Second) // 23:58 to 00:43
				recs = append(recs, record(at, fmt.Sprintf("svc-%d", i%5), 200+i%4*100, int64(i%97)))
				total++
			}
			if err := h.commit(t, "a1", recs); err != nil {
				t.Fatal(err)
			}
		}
		minute, hour, day := levelTotals(t, h, store.LevelMinute, "a1"), levelTotals(t, h, store.LevelHour, "a1"), levelTotals(t, h, store.LevelDay, "a1")
		if minute.Requests != int64(total) {
			t.Fatalf("minute rows hold %d requests, want %d", minute.Requests, total)
		}
		for name, got := range map[string]*analytics.Summary{"hour": hour, "day": day} {
			if err := sameCounts(minute, got); err != nil {
				t.Fatalf("%s rows vs minute rows: %v", name, err)
			}
		}
		if n := len(h.rows(t, store.LevelHour, "a1")); n != 2 {
			t.Fatalf("hour rows = %d, want 2 (23:00 and 00:00)", n)
		}
		if n := len(h.rows(t, store.LevelDay, "a1")); n != 2 {
			t.Fatalf("day rows = %d, want 2", n)
		}
		// Each hour row equals the merge of its own minutes.
		for _, hr := range h.rows(t, store.LevelHour, "a1") {
			mins := analytics.NewSummary()
			for _, m := range h.rows(t, store.LevelMinute, "a1") {
				if analytics.Floor(m.Start, time.Hour).Equal(hr.Start) {
					mins.Merge(decode(t, m))
				}
			}
			if err := sameCounts(mins, decode(t, hr)); err != nil {
				t.Fatalf("hour %s: %v", hr.Start, err)
			}
		}
	})
}

// TestLateRecordAfterRollupExact: a record that arrives after its minute's
// hour and day rows were written still counts exactly once at every level.
func TestLateRecordAfterRollupExact(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		var recs []json.RawMessage
		for i := range 60 {
			recs = append(recs, record(t0.Add(time.Duration(i)*time.Second), "svc", 200, 5))
		}
		if err := h.commit(t, "a1", recs); err != nil {
			t.Fatal(err)
		}
		h.clock.Add(3 * time.Hour)
		late := t0.Add(15 * time.Second)
		if err := h.commit(t, "a1", []json.RawMessage{record(late, "svc", 503, 900)}); err != nil {
			t.Fatal(err)
		}
		for _, level := range store.Levels {
			got := levelTotals(t, h, level, "a1")
			if got.Requests != 61 || got.Errors5xx() != 1 || got.Latency.Max != 900 {
				t.Fatalf("%s level: requests %d, 5xx %d, max %d; want 61, 1, 900", level, got.Requests, got.Errors5xx(), got.Latency.Max)
			}
		}
		m := h.rows(t, store.LevelMinute, "a1")
		if len(m) != 1 || !m[0].Start.Equal(t0) {
			t.Fatalf("the late record went to %v, want the 23:58 minute", m)
		}
	})
}

// TestReplayedBatchNotCounted: a batch whose progress does not move
// forward is refused, and its summaries roll back with it.
func TestReplayedBatchNotCounted(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		recs := []json.RawMessage{record(t0, "svc", 200, 5), record(t0, "svc", 200, 5)}
		if err := h.commit(t, "a1", recs); err != nil {
			t.Fatal(err)
		}
		h.off["a1"], h.seq["a1"] = 0, 0 // replay from the start
		if err := h.commit(t, "a1", recs); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("replayed batch = %v, want ErrConflict", err)
		}
		for _, level := range store.Levels {
			if got := levelTotals(t, h, level, "a1").Requests; got != 2 {
				t.Fatalf("%s requests = %d after a replay, want 2", level, got)
			}
		}
	})
}

func service(s store.Store, now func() time.Time) *analytics.Service {
	return &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps, Now: now}
}

// beat records coverage every 30 s from from to to.
func beat(t *testing.T, s store.Store, agent string, from, to time.Time) {
	t.Helper()
	for at := from; !at.After(to); at = at.Add(30 * time.Second) {
		if err := s.Summaries().Cover(context.Background(), agent, at, sink.CoverageJoin); err != nil {
			t.Fatal(err)
		}
	}
}

// TestIncompleteIntervalFlagged: a minute that overlaps a recorded ingest
// gap is not complete, and neither is the interval; its neighbours are.
func TestIncompleteIntervalFlagged(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
		beat(t, s, "a1", start, start.Add(11*time.Minute))
		var recs []json.RawMessage
		for i := range 10 {
			recs = append(recs, record(start.Add(time.Duration(i)*time.Minute+time.Second), "svc", 200, 5))
		}
		gap := store.IngestGap{Reason: store.GapBufferOverflow, FirstAt: start.Add(5*time.Minute + 10*time.Second), LastAt: start.Add(5*time.Minute + 20*time.Second)}
		h.clock.Set(start.Add(11 * time.Minute))
		if err := h.commit(t, "a1", recs, gap); err != nil {
			t.Fatal(err)
		}
		res, err := service(s, func() time.Time { return start.Add(time.Hour) }).Run(context.Background(), analytics.Query{
			AgentIDs: []string{"a1"}, From: start, To: start.Add(10 * time.Minute), Bucket: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if res.Complete || len(res.Buckets) != 10 {
			t.Fatalf("interval complete=%v with %d buckets, want false and 10", res.Complete, len(res.Buckets))
		}
		for i, b := range res.Buckets {
			if want := i != 5; b.Complete != want || b.Summary == nil || b.Summary.Requests != 1 {
				t.Errorf("bucket %s complete=%v summary=%v, want complete=%v and 1 request", b.Start.Format("15:04"), b.Complete, b.Summary, want)
			}
		}
	})
}

// TestMissingIntervalNotZero: minutes during which no ingestion ran are
// missing (nil), not zero; quiet minutes while it ran are zero.
func TestMissingIntervalNotZero(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
		beat(t, s, "a1", start, start.Add(3*time.Minute))                     // 10:00 to 10:03
		beat(t, s, "a1", start.Add(6*time.Minute), start.Add(10*time.Minute)) // 10:06 to 10:10
		h.clock.Set(start.Add(90 * time.Second))
		if err := h.commit(t, "a1", []json.RawMessage{record(start.Add(70*time.Second), "svc", 200, 5)}); err != nil {
			t.Fatal(err)
		}
		res, err := service(s, func() time.Time { return start.Add(time.Hour) }).Run(context.Background(), analytics.Query{
			AgentIDs: []string{"a1"}, From: start, To: start.Add(9 * time.Minute), Bucket: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		want := []int64{0, 1, 0, 0, -1, -1, 0, 0, 0} // -1 is missing; 10:03 is touched by the span's end
		for i, b := range res.Buckets {
			switch {
			case want[i] < 0 && b.Summary != nil:
				t.Errorf("%s = %d requests, want missing", b.Start.Format("15:04"), b.Summary.Requests)
			case want[i] >= 0 && (b.Summary == nil || b.Summary.Requests != want[i]):
				t.Errorf("%s = %v, want %d requests", b.Start.Format("15:04"), b.Summary, want[i])
			}
		}
		if res.Total == nil || res.Total.Requests != 1 || res.Complete {
			t.Fatalf("total %v complete %v, want 1 request and incomplete", res.Total, res.Complete)
		}
		// An agent that never ingested has no total at all.
		res, err = service(s, func() time.Time { return start.Add(time.Hour) }).Run(context.Background(), analytics.Query{
			AgentIDs: []string{"never"}, From: start, To: start.Add(9 * time.Minute)})
		if err != nil || res.Total != nil {
			t.Fatalf("agent without input: total %v, err %v; want nil", res.Total, err)
		}
	})
}

// TestHeartbeatSkipsPausedPipelines: coverage grows only for connected
// pipelines.
func TestHeartbeatSkipsPausedPipelines(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		c := &clock{t: t0}
		hb := sink.Heartbeat{Store: s.Summaries(), Now: c.Now, Pipelines: func() []ingest.Stats {
			return []ingest.Stats{{AgentID: "up"}, {AgentID: "down", Paused: true}}
		}}
		for range 5 {
			hb.Beat(context.Background())
			c.Add(sink.HeartbeatEvery)
		}
		spans, err := s.Summaries().Coverage(context.Background(), []string{"up", "down"}, t0.Add(-time.Hour), t0.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(spans) != 1 || spans[0].AgentID != "up" || !spans[0].From.Equal(t0) || !spans[0].To.Equal(t0.Add(2*time.Minute)) {
			t.Fatalf("spans = %+v, want one for up from 23:58 to 00:00", spans)
		}
	})
}

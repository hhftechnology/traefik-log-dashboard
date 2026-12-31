package sink_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// tenDays is the first of the ten simulated days the retention tests
// ingest.
var tenDays = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

// ingestDays commits, for each of n days from tenDays, one batch holding
// two requests in every hour of the day, and leaves the clock one hour
// after the last day.
func ingestDays(t *testing.T, h *harness, agent string, n int) {
	t.Helper()
	for d := range n {
		day := tenDays.Add(time.Duration(d) * 24 * time.Hour)
		h.clock.Set(day.Add(24*time.Hour - time.Minute))
		var recs []json.RawMessage
		for hr := range 24 {
			at := day.Add(time.Duration(hr) * time.Hour)
			recs = append(recs,
				record(at.Add(time.Duration(d+3)*time.Minute), "svc-a", 200, int64(10+hr)),
				record(at.Add(time.Duration(d+31)*time.Minute+7*time.Second), "svc-b", 500+hr%3, int64(40+d)))
		}
		if err := h.commit(t, agent, recs); err != nil {
			t.Fatal(err)
		}
	}
	h.clock.Set(tenDays.Add(time.Duration(n)*24*time.Hour + time.Hour))
}

// rangeTotals merges every row of a level over the whole test period.
func rangeTotals(t *testing.T, s store.Store, level store.SummaryLevel, agents ...string) (*analytics.Summary, int) {
	t.Helper()
	return totalsFrom(t, s, level, tenDays.Add(-24*time.Hour), agents...)
}

// totalsFrom merges every row of a level from from to the end of the test
// period.
func totalsFrom(t *testing.T, s store.Store, level store.SummaryLevel, from time.Time, agents ...string) (*analytics.Summary, int) {
	t.Helper()
	rows, err := s.Summaries().Range(context.Background(), level, agents, from, tenDays.Add(40*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	total := analytics.NewSummary()
	for _, r := range rows {
		total.Merge(decode(t, r))
	}
	return total, len(rows)
}

func newPruner(s store.Store, c *clock, r analytics.Retention) *analytics.Pruner {
	return &analytics.Pruner{
		Store:     s.Summaries(),
		Retention: func(context.Context) (analytics.Retention, error) { return r, nil },
		Now:       c.Now,
		Pause:     time.Millisecond,
	}
}

// TestPrunePreservesAggregateTotals (#212): ten days of traffic, pruned
// to two days of minute rows and five days of hour rows, keep the same
// totals in the day rows, and in the hour rows still kept, as the minute
// rows had before the prune; a query over the ten days still counts every
// request.
func TestPrunePreservesAggregateTotals(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		ingestDays(t, h, "a1", 10)
		before, minuteRows := rangeTotals(t, s, store.LevelMinute, "a1")
		if before.Requests != 480 || minuteRows != 480 {
			t.Fatalf("before the prune: %d requests in %d minute rows, want 480 in 480", before.Requests, minuteRows)
		}
		r := analytics.Retention{Minute: 2 * 24 * time.Hour, Hour: 5 * 24 * time.Hour, Day: 365 * 24 * time.Hour}
		now := h.clock.Now()
		hourCut := r.Cutoff(store.LevelHour, now)
		beforeHours, _ := totalsFrom(t, s, store.LevelMinute, hourCut, "a1")
		if _, err := newPruner(s, h.clock, r).Cycle(context.Background()); err != nil {
			t.Fatal(err)
		}
		days, _ := rangeTotals(t, s, store.LevelDay, "a1")
		if err := sameCounts(before, days); err != nil {
			t.Fatalf("day totals after the prune: %v", err)
		}
		hours, _ := totalsFrom(t, s, store.LevelHour, tenDays, "a1")
		if err := sameCounts(beforeHours, hours); err != nil || hours.Requests == 0 {
			t.Fatalf("hour totals after the prune (%d requests): %v", hours.Requests, err)
		}
		// Only what is younger than the retention is left at each level.
		rows, _ := s.Summaries().Range(context.Background(), store.LevelMinute, []string{"a1"}, tenDays, now)
		for _, row := range rows {
			if row.Start.Before(r.Cutoff(store.LevelMinute, now)) {
				t.Fatalf("minute row at %s is older than the minute cutoff %s", row.Start, r.Cutoff(store.LevelMinute, now))
			}
		}
		if len(rows) == 0 || len(rows) >= minuteRows {
			t.Fatalf("%d minute rows left of %d", len(rows), minuteRows)
		}
		hourRows, _ := s.Summaries().Range(context.Background(), store.LevelHour, []string{"a1"}, tenDays, now)
		if len(hourRows) == 0 || hourRows[0].Start.Before(hourCut) {
			t.Fatalf("hour rows start at %v, want none before %s", hourRows, hourCut)
		}
		svc := &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps, Now: h.clock.Now,
			Retention: func(context.Context) (analytics.Retention, error) { return r, nil }}
		res, err := svc.Run(context.Background(), analytics.Query{AgentIDs: []string{"a1"}, From: tenDays, To: now})
		if err != nil {
			t.Fatal(err)
		}
		if res.Total == nil || res.Total.Requests != before.Requests {
			t.Fatalf("query over the ten days = %+v, want %d requests", res.Total, before.Requests)
		}
		if res.Level != store.LevelDay && res.Level != store.LevelHour {
			t.Fatalf("query over pruned minutes read %s rows", res.Level)
		}
	})
}

// rowCount counts the agents' rows of a level over the test period.
func rowCount(t *testing.T, s store.Store, level store.SummaryLevel, agents ...string) int {
	t.Helper()
	_, n := rangeTotals(t, s, level, agents...)
	return n
}

// TestPruneOnlyAfterRollup: a minute row whose hour row is missing, or an
// hour row whose day row is missing, is never pruned, however old; rows
// whose wider row exists are.
func TestPruneOnlyAfterRollup(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		ctx := context.Background()
		sm := s.Summaries()
		one := func([]byte) ([]byte, int64, error) { return []byte(`{"v":1}`), 1, nil }
		put := func(level store.SummaryLevel, start time.Time) {
			t.Helper()
			err := s.Ingest().Commit(ctx, store.IngestBatch{AgentID: "a1"}, func(ctx context.Context, tx store.Tx) error {
				return sm.MergeTx(ctx, tx, level, "a1", start, one)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		old := tenDays.Add(3 * time.Hour)
		put(store.LevelMinute, old.Add(5*time.Minute)) // no hour row: kept
		put(store.LevelHour, old.Add(24*time.Hour))    // no day row: kept
		put(store.LevelMinute, old.Add(48*time.Hour))  // with its hour row: pruned
		put(store.LevelHour, old.Add(48*time.Hour))    //   and that hour row has its day row: pruned
		put(store.LevelDay, analytics.Floor(old.Add(48*time.Hour), analytics.Day))
		c := &clock{t: tenDays.Add(400 * 24 * time.Hour)}
		r := analytics.Retention{Minute: time.Hour, Hour: 24 * time.Hour, Day: 3650 * 24 * time.Hour}
		rep, err := newPruner(s, c, r).Cycle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Deleted["minute"] != 1 || rep.Deleted["hour"] != 1 || rep.Deleted["day"] != 0 {
			t.Fatalf("deleted %v, want one minute and one hour row", rep.Deleted)
		}
		minutes, _ := sm.Range(ctx, store.LevelMinute, []string{"a1"}, tenDays, c.Now())
		hours, _ := sm.Range(ctx, store.LevelHour, []string{"a1"}, tenDays, c.Now())
		if len(minutes) != 1 || !minutes[0].Start.Equal(old.Add(5*time.Minute)) || len(hours) != 1 || !hours[0].Start.Equal(old.Add(24*time.Hour)) {
			t.Fatalf("left minutes %v and hours %v, want the two without a wider row", minutes, hours)
		}
	})
}

// faulty fails PruneBatch once, after failAfter successful batches.
type faulty struct {
	store.Summaries
	failAfter, calls int
}

var errOutage = errors.New("store outage")

func (f *faulty) PruneBatch(ctx context.Context, target store.PruneTarget, agentID string, before time.Time, limit int) (int, error) {
	f.calls++
	if f.calls == f.failAfter+1 {
		return 0, errOutage
	}
	return f.Summaries.PruneBatch(ctx, target, agentID, before, limit)
}

// TestPruneInterruptedResumes: a cycle stopped by a kill (its context
// ends) or by a store outage mid-agent leaves its place in the prune
// state; the next cycle resumes there, every old row goes exactly once,
// the counted deletions equal the rows that went and the totals stay.
func TestPruneInterruptedResumes(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		h := newHarness(s)
		agents := []string{"a1", "a2", "a3"}
		for _, a := range agents {
			ingestDays(t, h, a, 4)
		}
		ctx := context.Background()
		before, _ := rangeTotals(t, s, store.LevelDay, agents...)
		minutes := rowCount(t, s, store.LevelMinute, agents...)
		r := analytics.Retention{Minute: time.Hour, Hour: 365 * 24 * time.Hour, Day: 365 * 24 * time.Hour}

		// A kill: the context ends after the first batch of a2.
		kctx, kill := context.WithCancel(ctx)
		p := newPruner(s, h.clock, r)
		p.BatchRows = 20
		p.AfterBatch = func(target store.PruneTarget, agent string, n int) {
			if agent == "a2" {
				kill()
			}
		}
		if _, err := p.Cycle(kctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("killed cycle = %v", err)
		}
		st, err := s.Summaries().PruneState(ctx, store.PruneTarget(store.LevelMinute))
		if err != nil || st.Agent != "a2" || !st.Finished.IsZero() {
			t.Fatalf("state after the kill = %+v %v, want a2 in progress", st, err)
		}

		// A store outage on the next batch of the resumed cycle.
		f := &faulty{Summaries: s.Summaries(), failAfter: 1}
		p = newPruner(s, h.clock, r)
		p.Store, p.BatchRows = f, 20
		if _, err := p.Cycle(ctx); !errors.Is(err, errOutage) {
			t.Fatalf("cycle during the outage = %v", err)
		}
		if f.calls != 2 {
			t.Fatalf("the resumed cycle made %d calls before the outage", f.calls)
		}

		// After the outage the cycle completes.
		p = newPruner(s, h.clock, r)
		p.BatchRows = 20
		if _, err := p.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		left := rowCount(t, s, store.LevelMinute, agents...)
		cut := r.Cutoff(store.LevelMinute, h.clock.Now())
		rows, _ := s.Summaries().Range(ctx, store.LevelMinute, agents, tenDays, cut)
		if len(rows) != 0 {
			t.Fatalf("%d minute rows before the cutoff are left", len(rows))
		}
		st, _ = s.Summaries().PruneState(ctx, store.PruneTarget(store.LevelMinute))
		if st.Deleted != int64(minutes-left) || st.Agent != "" || st.Finished.IsZero() {
			t.Fatalf("state = %+v, want %d deleted and no cycle in progress", st, minutes-left)
		}
		after, _ := rangeTotals(t, s, store.LevelDay, agents...)
		if err := sameCounts(before, after); err != nil {
			t.Fatalf("day totals after the resumed prune: %v", err)
		}
	})
}

// TestOldestAvailableReported: each level reports from when it holds data,
// never before its cutoff, and nothing for a level with no rows; a query
// over pruned minutes says it read hour rows.
func TestOldestAvailableReported(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		ctx := context.Background()
		r := analytics.Retention{Minute: 2 * 24 * time.Hour, Hour: 5 * 24 * time.Hour, Day: 365 * 24 * time.Hour}
		empty, err := analytics.OldestAvailable(ctx, s.Summaries(), r, tenDays)
		if err != nil || len(empty) != 0 {
			t.Fatalf("empty store = %v %v, want nothing", empty, err)
		}
		h := newHarness(s)
		ingestDays(t, h, "a1", 4)
		ingestDays(t, h, "a2", 10)
		now := h.clock.Now()
		// Before any prune the minute level is held from its cutoff.
		got, err := analytics.OldestAvailable(ctx, s.Summaries(), r, now)
		if err != nil {
			t.Fatal(err)
		}
		if !got[store.LevelMinute].Equal(r.Cutoff(store.LevelMinute, now)) || !got[store.LevelDay].Equal(tenDays) {
			t.Fatalf("before the prune: %v", got)
		}
		if _, err := newPruner(s, h.clock, r).Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		got, err = analytics.OldestAvailable(ctx, s.Summaries(), r, now)
		if err != nil {
			t.Fatal(err)
		}
		for level, at := range got {
			if at.Before(r.Cutoff(level, now)) {
				t.Errorf("%s oldest %s is before its cutoff %s", level, at, r.Cutoff(level, now))
			}
		}
		if want := r.Cutoff(store.LevelHour, now); !got[store.LevelHour].Equal(want) {
			t.Fatalf("hour oldest = %s, want %s", got[store.LevelHour], want)
		}
		svc := &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps, Now: h.clock.Now,
			Retention: func(context.Context) (analytics.Retention, error) { return r, nil }}
		res, err := svc.Run(ctx, analytics.Query{AgentIDs: []string{"a2"}, From: now.Add(-4 * 24 * time.Hour), To: now, Bucket: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if res.Level != store.LevelHour || res.Bucket != time.Hour {
			t.Fatalf("a minute query over pruned minutes read %s rows in %s buckets, want hour", res.Level, res.Bucket)
		}
		res, err = svc.Run(ctx, analytics.Query{AgentIDs: []string{"a2"}, From: now.Add(-time.Hour), To: now})
		if err != nil || res.Level != store.LevelMinute {
			t.Fatalf("a recent query read %s rows (%v), want minute", res.Level, err)
		}
	})
}

// TestRetentionChangeTakesEffectNextCycle: the pruner reads the stored
// retention at every cycle, so a shorter minute retention saved between
// two cycles prunes more at the second.
func TestRetentionChangeTakesEffectNextCycle(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store) {
		ctx := context.Background()
		h := newHarness(s)
		ingestDays(t, h, "a1", 10)
		rs := &analytics.RetentionSettings{Store: s.Settings()}
		p := &analytics.Pruner{Store: s.Summaries(), Retention: rs.Get, Now: h.clock.Now, Pause: time.Millisecond}
		first, err := p.Cycle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		kept := rowCount(t, s, store.LevelMinute, "a1")
		two := 2 * 24 * time.Hour
		if _, err := rs.Update(ctx, analytics.RetentionPatch{Minute: &two}); err != nil {
			t.Fatal(err)
		}
		second, err := p.Cycle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if first.Deleted["minute"] == 0 || second.Deleted["minute"] == 0 || rowCount(t, s, store.LevelMinute, "a1") >= kept {
			t.Fatalf("first cycle deleted %d minute rows, second %d after the change", first.Deleted["minute"], second.Deleted["minute"])
		}
		rows, _ := s.Summaries().Range(ctx, store.LevelMinute, []string{"a1"}, tenDays, h.clock.Now())
		if cut := (analytics.Retention{Minute: two}).Cutoff(store.LevelMinute, h.clock.Now()); len(rows) == 0 || rows[0].Start.Before(cut) {
			t.Fatalf("minute rows start at %v after the change, want none before %s", rows, cut)
		}
	})
}

// TestPruneDoesNotStallIngest: while a large backlog of old minute rows
// is pruned in batches, ingest batches keep committing, each within
// ingestBound, and none fails for a busy store.
func TestPruneDoesNotStallIngest(t *testing.T) {
	const ingestBound = 2 * time.Second // generous for -race on shared runners
	eachEngine(t, func(t *testing.T, s store.Store) {
		ctx := context.Background()
		h := newHarness(s)
		for _, a := range []string{"a1", "a2"} {
			ingestDays(t, h, a, 10)
		}
		r := analytics.Retention{Minute: time.Hour, Hour: 365 * 24 * time.Hour, Day: 365 * 24 * time.Hour}
		p := newPruner(s, h.clock, r)
		p.BatchRows = 50
		done := make(chan error, 1)
		go func() { _, err := p.Cycle(ctx); done <- err }()
		var worst time.Duration
		commits := 0
		now := h.clock.Now()
		for running := true; running; {
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
				running = false
			default:
				began := time.Now()
				if err := h.commit(t, "a3", []json.RawMessage{record(now, "svc-c", 200, 5)}); err != nil {
					t.Fatalf("ingest during the prune: %v", err)
				}
				worst = max(worst, time.Since(began))
				commits++
			}
		}
		t.Logf("%d ingest commits during the prune, slowest %s", commits, worst)
		if worst > ingestBound {
			t.Fatalf("slowest ingest commit during the prune took %s, over %s", worst, ingestBound)
		}
		if n := rowCount(t, s, store.LevelMinute, "a1", "a2"); n > 2*60 {
			t.Fatalf("%d minute rows left, want at most two hours' worth", n)
		}
	})
}

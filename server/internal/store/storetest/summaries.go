package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// testSummaries: rows merge inside an ingest transaction and roll back
// with it; keys must be aligned; coverage spans join or start anew.
func testSummaries(t *testing.T, s store.Store) { testSummariesOf(t, s, s.Summaries()) }

// testGeoSummaries runs the same checks on the geography breakdown's
// tables (T27.3) and checks that the two families never see each
// other's rows.
func testGeoSummaries(t *testing.T, s store.Store) {
	testSummariesOf(t, s, s.GeoSummaries())
	ctx := context.Background()
	rows, err := s.Summaries().Range(ctx, store.LevelMinute, []string{"a1"}, time.Unix(0, 0), time.Now().Add(time.Hour))
	ok(t, err)
	if len(rows) != 0 {
		t.Fatalf("request summaries see %d geography rows", len(rows))
	}
	spans, err := s.Summaries().Coverage(ctx, []string{"a1"}, time.Unix(0, 0), time.Now().Add(time.Hour))
	ok(t, err)
	if len(spans) != 0 {
		t.Fatalf("request coverage sees %d geography spans", len(spans))
	}
}

func testSummariesOf(t *testing.T, s store.Store, sm store.Summaries) {
	ctx := context.Background()
	minute := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	add := func(n int64) store.MergeFunc {
		return func(old []byte) ([]byte, int64, error) {
			var cur int64
			if old != nil {
				cur = int64(old[0])
			}
			return []byte{byte(cur + n)}, cur + n, nil
		}
	}
	commit := func(off int64, fn func(context.Context, store.Tx) error) error {
		return s.Ingest().Commit(ctx, store.IngestBatch{AgentID: "a1",
			Progress: []store.IngestProgress{{Source: "src", Generation: 1, Offset: off, Seq: off}}}, fn)
	}
	ok(t, commit(1, func(ctx context.Context, tx store.Tx) error {
		if err := sm.MergeTx(ctx, tx, store.LevelMinute, "a1", minute, add(3)); err != nil {
			return err
		}
		return sm.MergeTx(ctx, tx, store.LevelMinute, "a1", minute, add(2))
	}))
	// A failing batch leaves the row as it was.
	boom := errors.New("boom")
	if err := commit(2, func(ctx context.Context, tx store.Tx) error {
		if err := sm.MergeTx(ctx, tx, store.LevelMinute, "a1", minute, add(40)); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("failing batch = %v", err)
	}
	rows := must(sm.Range(ctx, store.LevelMinute, []string{"a1", "a2"}, minute.Add(-time.Hour), minute.Add(time.Minute)))(t)
	if len(rows) != 1 || rows[0].Requests != 5 || rows[0].Payload[0] != 5 || !rows[0].Start.Equal(minute) || rows[0].AgentID != "a1" {
		t.Fatalf("rows = %+v, want one with 5", rows)
	}
	if rows := must(sm.Range(ctx, store.LevelMinute, []string{"a1"}, minute.Add(time.Minute), minute.Add(time.Hour)))(t); len(rows) != 0 {
		t.Fatalf("range after the row = %+v", rows)
	}
	isErr(t, store.ErrInvalid)(struct{}{}, commit(3, func(ctx context.Context, tx store.Tx) error {
		return sm.MergeTx(ctx, tx, store.LevelHour, "a1", minute, add(1)) // not on an hour
	}))

	at := minute
	ok(t, sm.Cover(ctx, "a1", at, 90*time.Second))
	ok(t, sm.Cover(ctx, "a1", at.Add(30*time.Second), 90*time.Second))
	ok(t, sm.Cover(ctx, "a1", at.Add(60*time.Second), 90*time.Second))
	ok(t, sm.Cover(ctx, "a1", at.Add(10*time.Minute), 90*time.Second)) // a hole: new span
	ok(t, commit(4, func(ctx context.Context, tx store.Tx) error {
		return sm.CoverTx(ctx, tx, "a1", at.Add(11*time.Minute), 90*time.Second)
	}))
	spans := must(sm.Coverage(ctx, []string{"a1"}, at.Add(-time.Hour), at.Add(time.Hour)))(t)
	if len(spans) != 2 || !spans[0].To.Equal(at.Add(time.Minute)) || !spans[1].From.Equal(at.Add(10*time.Minute)) ||
		!spans[1].To.Equal(at.Add(11*time.Minute)) {
		t.Fatalf("spans = %+v", spans)
	}
	if spans := must(sm.Coverage(ctx, []string{"a1"}, at.Add(2*time.Minute), at.Add(5*time.Minute)))(t); len(spans) != 0 {
		t.Fatalf("spans in the hole = %+v", spans)
	}
}

// testPrune: the prune state starts empty, batches refuse bad arguments,
// a batch counts what it deleted with its agent, and finishing clears the
// agent and records the time.
func testPrune(t *testing.T, s store.Store) { testPruneOf(t, s, s.Summaries()) }

// testGeoPrune prunes the geography breakdown's tables alone (T27.3).
func testGeoPrune(t *testing.T, s store.Store) { testPruneOf(t, s, s.GeoSummaries()) }

func testPruneOf(t *testing.T, s store.Store, sm store.Summaries) {
	ctx := context.Background()
	target := store.PruneTarget(store.LevelDay)
	if st := must(sm.PruneState(ctx, target))(t); st != (store.PruneState{}) {
		t.Fatalf("new state = %+v", st)
	}
	if _, ok, err := sm.NextPruneAgent(ctx, target, ""); ok || err != nil {
		t.Fatalf("next agent on an empty table = %v %v", ok, err)
	}
	isErr(t, store.ErrInvalid)(sm.PruneBatch(ctx, "week", "a1", time.Now(), 10))
	isErr(t, store.ErrInvalid)(sm.PruneBatch(ctx, target, "", time.Now(), 10))
	isErr(t, store.ErrInvalid)(sm.PruneBatch(ctx, target, "a1", time.Now(), 0))
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	one := func([]byte) ([]byte, int64, error) { return []byte{1}, 1, nil }
	for _, id := range []string{"a2", "a1"} {
		ok(t, s.Ingest().Commit(ctx, store.IngestBatch{AgentID: id}, func(ctx context.Context, tx store.Tx) error {
			for d := range 3 {
				if err := sm.MergeTx(ctx, tx, store.LevelDay, id, day.Add(time.Duration(d)*24*time.Hour), one); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	if id, ok, err := sm.NextPruneAgent(ctx, target, ""); id != "a1" || !ok || err != nil {
		t.Fatalf("first agent = %q %v %v", id, ok, err)
	}
	if id, ok, _ := sm.NextPruneAgent(ctx, target, "a1"); id != "a2" || !ok {
		t.Fatalf("agent after a1 = %q %v", id, ok)
	}
	if oldest, ok, err := sm.Oldest(ctx, store.LevelDay, "a1"); !ok || err != nil || !oldest.Equal(day) {
		t.Fatalf("oldest = %s %v %v", oldest, ok, err)
	}
	if n := must(sm.PruneBatch(ctx, target, "a1", day.Add(48*time.Hour), 1))(t); n != 1 {
		t.Fatalf("first batch deleted %d", n)
	}
	if n := must(sm.PruneBatch(ctx, target, "a1", day.Add(48*time.Hour), 5))(t); n != 1 {
		t.Fatalf("second batch deleted %d", n)
	}
	if st := must(sm.PruneState(ctx, target))(t); st.Agent != "a1" || st.Deleted != 2 || !st.Finished.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	at := day.Add(72 * time.Hour)
	ok(t, sm.FinishPrune(ctx, target, at))
	if st := must(sm.PruneState(ctx, target))(t); st.Agent != "" || st.Deleted != 2 || !st.Finished.Equal(at) {
		t.Fatalf("finished state = %+v", st)
	}
	if rows := must(sm.Range(ctx, store.LevelDay, []string{"a1", "a2"}, day, at))(t); len(rows) != 4 {
		t.Fatalf("%d rows left, want a1's last day and a2's three", len(rows))
	}
}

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
func testSummaries(t *testing.T, s store.Store) {
	ctx := context.Background()
	sm := s.Summaries()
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

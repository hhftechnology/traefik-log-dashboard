package storetest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func progressRow(src string, gen, off, seq int64) store.IngestProgress {
	return store.IngestProgress{Source: src, Generation: gen, Offset: off, Seq: seq}
}

// testIngestProgress: progress, cursor and gaps round trip per agent,
// progress only moves forward and a refused batch stores nothing.
func testIngestProgress(t *testing.T, s store.Store) {
	ctx := context.Background()
	in := s.Ingest()
	st := must(in.State(ctx, "agent-001"))(t)
	if st.Cursor != "" || len(st.Progress) != 0 {
		t.Fatalf("new agent state = %+v, want empty", st)
	}
	at := time.Date(2026, 3, 1, 12, 0, 0, 123456000, time.UTC)
	ok(t, in.Commit(ctx, store.IngestBatch{AgentID: "agent-001", Cursor: "c1",
		Progress: []store.IngestProgress{progressRow("src-b", 1, 100, 1), progressRow("src-a", 2, 50, 4)},
		Gaps: []store.IngestGap{{Source: "src-a", FromCursor: "c0", ToCursor: "c1", Reason: store.GapRotated,
			FirstAt: at, LastAt: at.Add(time.Second)}}}, nil))
	ok(t, in.Commit(ctx, store.IngestBatch{AgentID: "agent-002", Cursor: "x1",
		Progress: []store.IngestProgress{progressRow("src-a", 1, 10, 1)}}, nil))
	// A batch with no cursor keeps the stored one.
	ok(t, in.Commit(ctx, store.IngestBatch{AgentID: "agent-001",
		Progress: []store.IngestProgress{progressRow("src-b", 1, 200, 2)},
		Gaps:     []store.IngestGap{{Reason: store.GapCursorExpired, FirstAt: at, LastAt: at}}}, nil))

	st = must(in.State(ctx, "agent-001"))(t)
	if st.Cursor != "c1" || len(st.Progress) != 2 || st.Progress[0].Source != "src-a" || st.Progress[1].Offset != 200 ||
		st.Progress[1].Seq != 2 || st.Progress[0].AgentID != "agent-001" || st.Progress[0].UpdatedAt.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	gaps := must(in.Gaps(ctx, "agent-001"))(t)
	if len(gaps) != 2 || gaps[0].Reason != store.GapRotated || !gaps[0].FirstAt.Equal(at) ||
		!gaps[0].LastAt.Equal(at.Add(time.Second)) || gaps[0].FromCursor != "c0" || gaps[0].ToCursor != "c1" ||
		gaps[1].Source != "" || gaps[1].ID <= gaps[0].ID || gaps[0].FirstAt.Location() != time.UTC {
		t.Fatalf("gaps = %+v", gaps)
	}
	if other := must(in.Gaps(ctx, "agent-002"))(t); len(other) != 0 {
		t.Fatalf("agent-002 gaps = %+v", other)
	}

	// Not ahead: the same position, an earlier offset, an older generation.
	for _, p := range []store.IngestProgress{progressRow("src-b", 1, 200, 3), progressRow("src-b", 1, 150, 3),
		progressRow("src-a", 1, 900, 5)} {
		err := in.Commit(ctx, store.IngestBatch{AgentID: "agent-001", Cursor: "c9",
			Progress: []store.IngestProgress{progressRow("src-c", 1, 0, 1), p},
			Gaps:     []store.IngestGap{{Reason: store.GapTruncated, FirstAt: at, LastAt: at}}}, nil)
		if !errors.Is(err, store.ErrConflict) {
			t.Fatalf("commit %+v = %v, want conflict", p, err)
		}
	}
	after := must(in.State(ctx, "agent-001"))(t)
	if after.Cursor != "c1" || !slices.EqualFunc(after.Progress, st.Progress, func(a, b store.IngestProgress) bool {
		return a.Source == b.Source && a.Generation == b.Generation && a.Offset == b.Offset && a.Seq == b.Seq
	}) || len(must(in.Gaps(ctx, "agent-001"))(t)) != 2 {
		t.Fatalf("a refused batch changed the state: %+v", after)
	}
	// A new generation moves forward even at a lower offset.
	ok(t, in.Commit(ctx, store.IngestBatch{AgentID: "agent-001", Progress: []store.IngestProgress{progressRow("src-a", 3, 0, 5)}}, nil))

	for _, bad := range []store.IngestBatch{
		{},
		{AgentID: "a", Progress: []store.IngestProgress{progressRow("", 1, 0, 0)}},
		{AgentID: "a", Progress: []store.IngestProgress{progressRow("s", 0, 0, 0)}},
		{AgentID: "a", Progress: []store.IngestProgress{progressRow("s", 1, 0, 0), progressRow("s", 1, 1, 0)}},
		{AgentID: "a", Gaps: []store.IngestGap{{Reason: "lost", FirstAt: at, LastAt: at}}},
		{AgentID: "a", Gaps: []store.IngestGap{{Reason: store.GapRotated, FirstAt: at, LastAt: at.Add(-time.Second)}}},
	} {
		if err := in.Commit(ctx, bad, nil); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("commit %+v = %v, want invalid", bad, err)
		}
	}

	// A restarted agent's sources are stored anew, even at lower offsets,
	// and the others are forgotten; other agents are not touched. A second
	// writer that restarted from the same cursor is refused.
	restart := store.IngestBatch{AgentID: "agent-001", Cursor: "n1", Restart: true, After: "c1",
		Progress: []store.IngestProgress{progressRow("src-b", 1, 10, 1)}}
	ok(t, in.Commit(ctx, restart, nil))
	if err := in.Commit(ctx, restart, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second restart from one cursor = %v, want conflict", err)
	}
	st = must(in.State(ctx, "agent-001"))(t)
	if st.Cursor != "n1" || len(st.Progress) != 1 || st.Progress[0].Source != "src-b" || st.Progress[0].Offset != 10 {
		t.Fatalf("restarted state = %+v", st)
	}
	if st = must(in.State(ctx, "agent-002"))(t); st.Cursor != "x1" || len(st.Progress) != 1 {
		t.Fatalf("agent-002 state = %+v", st)
	}
}

// testIngestRollback: an apply that fails rolls back its own writes and
// the batch's progress, and apply writes through the batch's transaction.
func testIngestRollback(t *testing.T, s store.Store) {
	ctx := context.Background()
	in := s.Ingest()
	q := map[string]string{
		"sqlite":   `INSERT INTO settings (key, value, updated_at) VALUES ('ingest.test', '1', '2026-01-01T00:00:00.000000Z')`,
		"postgres": `INSERT INTO settings (key, value, updated_at) VALUES ('ingest.test', '1', now())`,
	}
	boom := errors.New("sink failed")
	err := in.Commit(ctx, store.IngestBatch{AgentID: "agent-001", Cursor: "c1",
		Progress: []store.IngestProgress{progressRow("src-a", 1, 10, 1)}}, func(ctx context.Context, tx store.Tx) error {
		if _, err := tx.Exec(ctx, q[tx.Engine()]); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("commit = %v, want the sink's error", err)
	}
	if st := must(in.State(ctx, "agent-001"))(t); st.Cursor != "" || len(st.Progress) != 0 {
		t.Fatalf("state after rollback = %+v", st)
	}
	isErr(t, store.ErrNotFound)(s.Settings().Get(ctx, "ingest.test"))

	ok(t, in.Commit(ctx, store.IngestBatch{AgentID: "agent-001", Cursor: "c1",
		Progress: []store.IngestProgress{progressRow("src-a", 1, 10, 1)}}, func(ctx context.Context, tx store.Tx) error {
		n, err := tx.Exec(ctx, q[tx.Engine()])
		if err == nil && n != 1 {
			t.Errorf("rows changed = %d, want 1", n)
		}
		return err
	}))
	if v := must(s.Settings().Get(ctx, "ingest.test"))(t); string(v) != "1" {
		t.Fatalf("setting written in the batch = %q", v)
	}
}

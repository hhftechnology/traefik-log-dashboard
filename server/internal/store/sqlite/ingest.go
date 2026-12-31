package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type ingest struct{ s *Store }

// Ingest returns the ingestion progress store.
func (s *Store) Ingest() store.Ingest { return ingest{s} }

// sqlTx is the store.Tx of one SQLite write transaction.
type sqlTx struct{ tx *sql.Tx }

func (t sqlTx) Engine() string { return engine }

func (t sqlTx) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := t.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (t sqlTx) QueryRow(ctx context.Context, query string, args ...any) store.Row {
	return t.tx.QueryRowContext(ctx, query, args...)
}

func (x ingest) State(ctx context.Context, agentID string) (store.IngestState, error) {
	var st store.IngestState
	err := x.s.r.QueryRowContext(ctx, `SELECT cursor FROM ingest_cursors WHERE agent_id = ?`, agentID).Scan(&st.Cursor)
	if err != nil && err != sql.ErrNoRows {
		return store.IngestState{}, mapErr(err)
	}
	rows, err := x.s.r.QueryContext(ctx, `SELECT source, generation, "offset", seq, updated_at
		FROM ingest_progress WHERE agent_id = ? ORDER BY source`, agentID)
	if err != nil {
		return store.IngestState{}, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		p := store.IngestProgress{AgentID: agentID}
		var updated string
		if err := rows.Scan(&p.Source, &p.Generation, &p.Offset, &p.Seq, &updated); err != nil {
			return store.IngestState{}, mapErr(err)
		}
		if p.UpdatedAt, err = parseTime(updated); err != nil {
			return store.IngestState{}, fmt.Errorf("%w: ingest_progress.updated_at: %v", store.ErrUnavailable, err)
		}
		st.Progress = append(st.Progress, p)
	}
	return st, mapErr(rows.Err())
}

// Commit runs on the single write connection, so a batch never waits on
// another writer of this process; BEGIN IMMEDIATE takes the write lock
// before apply runs.
func (x ingest) Commit(ctx context.Context, b store.IngestBatch, apply func(context.Context, store.Tx) error) error {
	if err := store.ValidateIngestBatch(b); err != nil {
		return err
	}
	now := fmtTime(x.s.now())
	// An error of apply's own comes back as it is, so a sink's error
	// stays recognisable; the store's own errors are mapped as usual.
	var applyErr error
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		applyErr = nil
		if apply != nil {
			if err := apply(ctx, sqlTx{tx}); err != nil {
				applyErr = err
				return err
			}
		}
		if b.Restart {
			var stored string
			err := tx.QueryRowContext(ctx, `SELECT cursor FROM ingest_cursors WHERE agent_id = ?`, b.AgentID).Scan(&stored)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if stored != b.After {
				return fmt.Errorf("%w: %s was read on by another writer", store.ErrConflict, b.AgentID)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM ingest_progress WHERE agent_id = ?`, b.AgentID); err != nil {
				return err
			}
		}
		for _, p := range b.Progress {
			// The update only matches a position ahead of the stored one.
			res, err := tx.ExecContext(ctx, `INSERT INTO ingest_progress (agent_id, source, generation, "offset", seq, updated_at)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT (agent_id, source) DO UPDATE SET generation = excluded.generation,
					"offset" = excluded."offset", seq = excluded.seq, updated_at = excluded.updated_at
				WHERE (excluded.generation, excluded."offset") > (ingest_progress.generation, ingest_progress."offset")`,
				b.AgentID, p.Source, p.Generation, p.Offset, p.Seq, now)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n != 1 {
				return fmt.Errorf("%w: progress of %s/%s does not move forward", store.ErrConflict, b.AgentID, p.Source)
			}
		}
		if b.Cursor != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO ingest_cursors (agent_id, cursor, updated_at) VALUES (?, ?, ?)
				ON CONFLICT (agent_id) DO UPDATE SET cursor = excluded.cursor, updated_at = excluded.updated_at`,
				b.AgentID, b.Cursor, now); err != nil {
				return err
			}
		}
		for _, g := range b.Gaps {
			if _, err := tx.ExecContext(ctx, `INSERT INTO ingest_gaps (agent_id, source, from_cursor, to_cursor, reason, first_at, last_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, b.AgentID, g.Source, g.FromCursor, g.ToCursor, g.Reason,
				fmtTime(g.FirstAt), fmtTime(g.LastAt)); err != nil {
				return err
			}
		}
		return nil
	})
	if applyErr != nil {
		return applyErr
	}
	return err
}

func (x ingest) Gaps(ctx context.Context, agentID string) ([]store.IngestGap, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT id, source, from_cursor, to_cursor, reason, first_at, last_at
		FROM ingest_gaps WHERE agent_id = ? ORDER BY id`, agentID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.IngestGap
	for rows.Next() {
		g := store.IngestGap{AgentID: agentID}
		var first, last string
		if err := rows.Scan(&g.ID, &g.Source, &g.FromCursor, &g.ToCursor, &g.Reason, &first, &last); err != nil {
			return nil, mapErr(err)
		}
		if g.FirstAt, err = parseTime(first); err == nil {
			g.LastAt, err = parseTime(last)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: ingest_gaps times: %v", store.ErrUnavailable, err)
		}
		out = append(out, g)
	}
	return out, mapErr(rows.Err())
}

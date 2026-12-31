package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type ingest struct{ s *Store }

// Ingest returns the ingestion progress store.
func (s *Store) Ingest() store.Ingest { return ingest{s} }

// pgTx is the store.Tx of one PostgreSQL transaction.
type pgTx struct{ tx pgx.Tx }

func (t pgTx) Engine() string { return engine }

func (t pgTx) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	tag, err := t.tx.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (t pgTx) QueryRow(ctx context.Context, query string, args ...any) store.Row {
	return t.tx.QueryRow(ctx, query, args...)
}

func (x ingest) State(ctx context.Context, agentID string) (store.IngestState, error) {
	var st store.IngestState
	err := x.s.pool.QueryRow(ctx, `SELECT cursor FROM ingest_cursors WHERE agent_id = $1`, agentID).Scan(&st.Cursor)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return store.IngestState{}, mapErr(err)
	}
	rows, err := x.s.pool.Query(ctx, `SELECT source, generation, "offset", seq, updated_at
		FROM ingest_progress WHERE agent_id = $1 ORDER BY source`, agentID)
	if err != nil {
		return store.IngestState{}, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		p := store.IngestProgress{AgentID: agentID}
		if err := rows.Scan(&p.Source, &p.Generation, &p.Offset, &p.Seq, &p.UpdatedAt); err != nil {
			return store.IngestState{}, mapErr(err)
		}
		p.UpdatedAt = utc(p.UpdatedAt)
		st.Progress = append(st.Progress, p)
	}
	return st, mapErr(rows.Err())
}

// Commit takes a row lock on each source's progress through the upsert, so
// two writers of one agent's progress take turns and the second finds the
// first's position.
func (x ingest) Commit(ctx context.Context, b store.IngestBatch, apply func(context.Context, store.Tx) error) error {
	if err := store.ValidateIngestBatch(b); err != nil {
		return err
	}
	now := utc(x.s.now())
	// An error of apply's own comes back as it is, so a sink's error
	// stays recognisable; the store's own errors are mapped as usual.
	var applyErr error
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		applyErr = nil
		if apply != nil {
			if err := apply(ctx, pgTx{tx}); err != nil {
				applyErr = err
				return err
			}
		}
		if b.Restart {
			var stored string
			err := tx.QueryRow(ctx, `SELECT cursor FROM ingest_cursors WHERE agent_id = $1 FOR UPDATE`, b.AgentID).Scan(&stored)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if stored != b.After {
				return fmt.Errorf("%w: %s was read on by another writer", store.ErrConflict, b.AgentID)
			}
			if _, err := tx.Exec(ctx, `DELETE FROM ingest_progress WHERE agent_id = $1`, b.AgentID); err != nil {
				return err
			}
		}
		for _, p := range b.Progress {
			tag, err := tx.Exec(ctx, `INSERT INTO ingest_progress AS cur (agent_id, source, generation, "offset", seq, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (agent_id, source) DO UPDATE SET generation = excluded.generation,
					"offset" = excluded."offset", seq = excluded.seq, updated_at = excluded.updated_at
				WHERE (excluded.generation, excluded."offset") > (cur.generation, cur."offset")`,
				b.AgentID, p.Source, p.Generation, p.Offset, p.Seq, now)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("%w: progress of %s/%s does not move forward", store.ErrConflict, b.AgentID, p.Source)
			}
		}
		if b.Cursor != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO ingest_cursors (agent_id, cursor, updated_at) VALUES ($1, $2, $3)
				ON CONFLICT (agent_id) DO UPDATE SET cursor = excluded.cursor, updated_at = excluded.updated_at`,
				b.AgentID, b.Cursor, now); err != nil {
				return err
			}
		}
		for _, g := range b.Gaps {
			if _, err := tx.Exec(ctx, `INSERT INTO ingest_gaps (agent_id, source, from_cursor, to_cursor, reason, first_at, last_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, b.AgentID, g.Source, g.FromCursor, g.ToCursor, g.Reason,
				utc(g.FirstAt), utc(g.LastAt)); err != nil {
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
	rows, err := x.s.pool.Query(ctx, `SELECT id, source, from_cursor, to_cursor, reason, first_at, last_at
		FROM ingest_gaps WHERE agent_id = $1 ORDER BY id`, agentID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.IngestGap
	for rows.Next() {
		g := store.IngestGap{AgentID: agentID}
		if err := rows.Scan(&g.ID, &g.Source, &g.FromCursor, &g.ToCursor, &g.Reason, &g.FirstAt, &g.LastAt); err != nil {
			return nil, mapErr(err)
		}
		g.FirstAt, g.LastAt = utc(g.FirstAt), utc(g.LastAt)
		out = append(out, g)
	}
	return out, mapErr(rows.Err())
}

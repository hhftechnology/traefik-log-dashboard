package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (x summaries) NextPruneAgent(ctx context.Context, target store.PruneTarget, after string) (string, bool, error) {
	if !target.Valid() {
		return "", false, fmt.Errorf("%w: prune target %q is not known", store.ErrInvalid, target)
	}
	table, _ := x.f.PruneTable(target)
	var id string
	err := x.s.r.QueryRowContext(ctx, `SELECT agent_id FROM `+table+` WHERE agent_id > ? ORDER BY agent_id LIMIT 1`, after).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, mapErr(err)
	}
	return id, true, nil
}

// pruneSQL is the statement that deletes one batch of target's rows; its
// arguments are the agent twice, the bound and the limit.
func pruneSQL(f store.SummaryFamily, target store.PruneTarget) string {
	table, key := f.PruneTable(target)
	if target == store.PruneCoverage {
		return `DELETE FROM ` + f.CoverageTable() + ` WHERE agent_id = ? AND from_ms IN (
			SELECT from_ms FROM ` + f.CoverageTable() + ` WHERE agent_id = ? AND to_ms < ? ORDER BY from_ms LIMIT ?)`
	}
	level := store.SummaryLevel(target)
	cond := ""
	if wider, ok := level.Wider(); ok {
		cond = fmt.Sprintf(` AND EXISTS (SELECT 1 FROM %s w WHERE w.agent_id = m.agent_id
			AND w.start_ms = m.start_ms - (m.start_ms %% %d))`, f.Table(wider), wider.Width().Milliseconds())
	}
	return `DELETE FROM ` + table + ` WHERE agent_id = ? AND ` + key + ` IN (
		SELECT m.start_ms FROM ` + table + ` m WHERE m.agent_id = ? AND m.start_ms < ?` + cond + `
		ORDER BY m.start_ms LIMIT ?)`
}

func (x summaries) PruneBatch(ctx context.Context, target store.PruneTarget, agentID string, before time.Time, limit int) (int, error) {
	if err := store.ValidatePrune(target, agentID, limit); err != nil {
		return 0, err
	}
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, pruneSQL(x.f, target), agentID, agentID, before.UnixMilli(), limit)
		if err != nil {
			return err
		}
		if n, err = res.RowsAffected(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO `+x.f.PruneStateTable()+` (target, agent_id, deleted, finished_ms, updated_at)
			VALUES (?, ?, ?, NULL, ?) ON CONFLICT (target) DO UPDATE SET agent_id = excluded.agent_id,
				deleted = `+x.f.PruneStateTable()+`.deleted + excluded.deleted, updated_at = excluded.updated_at`,
			string(target), agentID, n, fmtTime(x.s.now()))
		return err
	})
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

func (x summaries) FinishPrune(ctx context.Context, target store.PruneTarget, at time.Time) error {
	if !target.Valid() {
		return fmt.Errorf("%w: prune target %q is not known", store.ErrInvalid, target)
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO `+x.f.PruneStateTable()+` (target, agent_id, deleted, finished_ms, updated_at)
			VALUES (?, '', 0, ?, ?) ON CONFLICT (target) DO UPDATE SET agent_id = '',
				finished_ms = excluded.finished_ms, updated_at = excluded.updated_at`,
			string(target), at.UnixMilli(), fmtTime(x.s.now()))
		return err
	})
}

func (x summaries) PruneState(ctx context.Context, target store.PruneTarget) (store.PruneState, error) {
	if !target.Valid() {
		return store.PruneState{}, fmt.Errorf("%w: prune target %q is not known", store.ErrInvalid, target)
	}
	var st store.PruneState
	var finished sql.NullInt64
	err := x.s.r.QueryRowContext(ctx, `SELECT agent_id, deleted, finished_ms FROM `+x.f.PruneStateTable()+` WHERE target = ?`,
		string(target)).Scan(&st.Agent, &st.Deleted, &finished)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return store.PruneState{}, nil
	case err != nil:
		return store.PruneState{}, mapErr(err)
	}
	if finished.Valid {
		st.Finished = time.UnixMilli(finished.Int64).UTC()
	}
	return st, nil
}

func (x summaries) Oldest(ctx context.Context, level store.SummaryLevel, agentID string) (time.Time, bool, error) {
	if !level.Valid() {
		return time.Time{}, false, fmt.Errorf("%w: summary level %q is not known", store.ErrInvalid, level)
	}
	var ms sql.NullInt64
	err := x.s.r.QueryRowContext(ctx, `SELECT MIN(start_ms) FROM `+x.f.Table(level)+` WHERE agent_id = ?`, agentID).Scan(&ms)
	if err != nil {
		return time.Time{}, false, mapErr(err)
	}
	if !ms.Valid {
		return time.Time{}, false, nil
	}
	return time.UnixMilli(ms.Int64).UTC(), true, nil
}

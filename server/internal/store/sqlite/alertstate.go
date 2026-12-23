package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (s *Store) AlertStates() store.AlertStates       { return alertStates{s} }
func (s *Store) AlertRuns() store.AlertRuns           { return alertRuns{s} }
func (s *Store) SchedulerLease() store.SchedulerLease { return lease{s} }

type alertStates struct{ s *Store }

const alertStateCols = `rule_id, agent_id, status, since_ms, window_end_ms, fired_window_end_ms, reason, skipped, updated_at`

func (x alertStates) List(ctx context.Context, ruleID string) ([]store.AlertState, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT `+alertStateCols+` FROM alert_rule_state WHERE rule_id = ? ORDER BY agent_id`, ruleID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.AlertState
	for rows.Next() {
		var st store.AlertState
		var since, end, fired int64
		var updated string
		if err := rows.Scan(&st.RuleID, &st.AgentID, &st.Status, &since, &end, &fired, &st.Reason, &st.Skipped, &updated); err != nil {
			return nil, mapErr(err)
		}
		st.Since, st.WindowEnd, st.FiredWindowEnd = store.TimeOrZero(since), store.TimeOrZero(end), store.TimeOrZero(fired)
		if st.UpdatedAt, err = parseTime(updated); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, st)
	}
	return out, mapErr(rows.Err())
}

func (x alertStates) Commit(ctx context.Context, c store.AlertCommit, fn func(store.AlertTx) error) error {
	if err := store.ValidateAlertState(c.State); err != nil {
		return err
	}
	st := c.State
	return x.s.write(ctx, func(tx *sql.Tx) error {
		now := fmtTime(x.s.now())
		args := []any{st.Status, store.MillisOrZero(st.Since), st.WindowEnd.UnixMilli(), store.MillisOrZero(st.FiredWindowEnd),
			st.Reason, st.Skipped, now}
		if c.Prev.IsZero() {
			res, err := tx.ExecContext(ctx, `INSERT INTO alert_rule_state (status, since_ms, window_end_ms,
				fired_window_end_ms, reason, skipped, updated_at, rule_id, agent_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (rule_id, agent_id) DO NOTHING`, append(args, st.RuleID, st.AgentID)...)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return store.ErrConflict
			}
		} else {
			res, err := tx.ExecContext(ctx, `UPDATE alert_rule_state SET status = ?, since_ms = ?, window_end_ms = ?,
				fired_window_end_ms = ?, reason = ?, skipped = ?, updated_at = ?
				WHERE rule_id = ? AND agent_id = ? AND window_end_ms = ?`,
				append(args, st.RuleID, st.AgentID, c.Prev.UnixMilli())...)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return store.ErrConflict
			}
		}
		var trig any
		if c.Triggered {
			trig = fmtTime(c.EvaluatedAt)
		}
		if err := affected(tx.ExecContext(ctx, `UPDATE alert_rules SET last_evaluated_at = ?,
			last_triggered_at = COALESCE(?, last_triggered_at) WHERE id = ?`, fmtTime(c.EvaluatedAt), trig, st.RuleID)); err != nil {
			return err
		}
		if fn == nil {
			return nil
		}
		return fn(alertTx{s: x.s, tx: tx})
	})
}

type alertTx struct {
	s  *Store
	tx *sql.Tx
}

func (t alertTx) AddEvent(ctx context.Context, e store.AlertEvent) (store.AlertEvent, error) {
	if err := store.ValidateAlertEvent(e); err != nil {
		return e, err
	}
	if e.ID == "" {
		e.ID = store.NewID("evt_")
	}
	e.CreatedAt = t.s.now().UTC().Truncate(time.Microsecond)
	_, err := t.tx.ExecContext(ctx, `INSERT INTO alert_events (id, rule_id, rule_name, agent_id, kind, window_start_ms,
		window_end_ms, complete, payload, created_at, origin_rule_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.RuleID, e.RuleName, e.AgentID, e.Kind, e.WindowStart.UnixMilli(), e.WindowEnd.UnixMilli(), e.Complete,
		e.Payload, fmtTime(e.CreatedAt), e.RuleID)
	return e, mapErr(err)
}

func (x alertStates) Events(ctx context.Context, ruleID string) ([]store.AlertEvent, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT id, COALESCE(rule_id, ''), rule_name, agent_id, kind, window_start_ms,
		window_end_ms, complete, payload, created_at FROM alert_events WHERE origin_rule_id = ?
		ORDER BY window_end_ms, agent_id`, ruleID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.AlertEvent
	for rows.Next() {
		var e store.AlertEvent
		var start, end int64
		var created string
		if err := rows.Scan(&e.ID, &e.RuleID, &e.RuleName, &e.AgentID, &e.Kind, &start, &end, &e.Complete, &e.Payload, &created); err != nil {
			return nil, mapErr(err)
		}
		e.WindowStart, e.WindowEnd = store.TimeOrZero(start), store.TimeOrZero(end)
		if e.CreatedAt, err = parseTime(created); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, e)
	}
	return out, mapErr(rows.Err())
}

type alertRuns struct{ s *Store }

const runCols = `id, rule_ids, status, queued_at, started_at, finished_at, triggered, error`

func scanRun(row scanner) (store.AlertRun, error) {
	var r store.AlertRun
	var ids, queued string
	var started, finished sql.NullString
	var trig sql.NullInt64
	if err := row.Scan(&r.ID, &ids, &r.Status, &queued, &started, &finished, &trig, &r.Error); err != nil {
		return r, mapErr(err)
	}
	if err := json.Unmarshal([]byte(ids), &r.RuleIDs); err != nil {
		return r, err
	}
	var err error
	if r.QueuedAt, err = parseTime(queued); err == nil {
		if r.StartedAt, err = parseTimePtr(started); err == nil {
			r.FinishedAt, err = parseTimePtr(finished)
		}
	}
	if trig.Valid {
		r.Triggered = &trig.Int64
	}
	return r, err
}

func (x alertRuns) Queue(ctx context.Context, ruleIDs []string, now time.Time) (store.AlertRun, error) {
	if ruleIDs == nil {
		ruleIDs = []string{}
	}
	ids, err := json.Marshal(ruleIDs)
	if err != nil {
		return store.AlertRun{}, err
	}
	id := store.NewID("run_")
	err = x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_runs (id, rule_ids, status, active, queued_at)
			VALUES (?, ?, 'queued', 1, ?)`, id, string(ids), fmtTime(now))
		return err
	})
	if err != nil {
		return store.AlertRun{}, err
	}
	return x.Get(ctx, id)
}

func (x alertRuns) Get(ctx context.Context, id string) (store.AlertRun, error) {
	return scanRun(x.s.r.QueryRowContext(ctx, `SELECT `+runCols+` FROM alert_runs WHERE id = ?`, id))
}

func (x alertRuns) Next(ctx context.Context) (store.AlertRun, error) {
	return scanRun(x.s.r.QueryRowContext(ctx, `SELECT `+runCols+` FROM alert_runs WHERE status = 'queued'
		ORDER BY queued_at, id LIMIT 1`))
}

func (x alertRuns) Start(ctx context.Context, id string, now time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE alert_runs SET status = 'running', started_at = ?
			WHERE id = ? AND status = 'queued'`, fmtTime(now), id))
	})
}

func (x alertRuns) Finish(ctx context.Context, id string, now time.Time, status string, triggered int64, errMsg string) error {
	if err := store.ValidateRunEnd(status); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE alert_runs SET status = ?, active = NULL, finished_at = ?,
			triggered = ?, error = ? WHERE id = ? AND status = 'running'`, status, fmtTime(now), triggered, errMsg, id))
	})
}

func (x alertRuns) FailRunning(ctx context.Context, now time.Time, errMsg string) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE alert_runs SET status = 'failed', active = NULL, finished_at = ?,
			triggered = 0, error = ? WHERE status = 'running'`, fmtTime(now), errMsg)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

type lease struct{ s *Store }

func (x lease) Acquire(ctx context.Context, name, holder string, now time.Time, ttl time.Duration) (bool, error) {
	if name == "" || holder == "" || ttl <= 0 {
		return false, store.ErrInvalid
	}
	var got bool
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO scheduler_lease (name, holder, expires_ms) VALUES (?, ?, ?)
			ON CONFLICT (name) DO UPDATE SET holder = excluded.holder, expires_ms = excluded.expires_ms
			WHERE scheduler_lease.holder = excluded.holder OR scheduler_lease.expires_ms <= ?`,
			name, holder, now.Add(ttl).UnixMilli(), now.UnixMilli())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		got = n > 0
		return err
	})
	return got, err
}

func (x lease) Release(ctx context.Context, name, holder string) error {
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM scheduler_lease WHERE name = ? AND holder = ?`, name, holder)
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

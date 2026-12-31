package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (s *Store) AlertStates() store.AlertStates       { return alertStates{s} }
func (s *Store) AlertRuns() store.AlertRuns           { return alertRuns{s} }
func (s *Store) SchedulerLease() store.SchedulerLease { return lease{s} }

type alertStates struct{ s *Store }

const alertStateCols = `rule_id, agent_id, status, since_ms, window_end_ms, fired_window_end_ms, reason, skipped, updated_at`

func (x alertStates) List(ctx context.Context, ruleID string) ([]store.AlertState, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT `+alertStateCols+` FROM alert_rule_state WHERE rule_id = $1 ORDER BY agent_id`, ruleID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.AlertState
	for rows.Next() {
		var st store.AlertState
		var since, end, fired int64
		if err := rows.Scan(&st.RuleID, &st.AgentID, &st.Status, &since, &end, &fired, &st.Reason, &st.Skipped, &st.UpdatedAt); err != nil {
			return nil, mapErr(err)
		}
		st.Since, st.WindowEnd, st.FiredWindowEnd = store.TimeOrZero(since), store.TimeOrZero(end), store.TimeOrZero(fired)
		st.UpdatedAt = utc(st.UpdatedAt)
		out = append(out, st)
	}
	return out, mapErr(rows.Err())
}

func (x alertStates) Commit(ctx context.Context, c store.AlertCommit, fn func(store.AlertTx) error) error {
	if err := store.ValidateAlertState(c.State); err != nil {
		return err
	}
	st := c.State
	return x.s.write(ctx, func(tx pgx.Tx) error {
		args := []any{st.Status, store.MillisOrZero(st.Since), st.WindowEnd.UnixMilli(), store.MillisOrZero(st.FiredWindowEnd),
			st.Reason, st.Skipped, utc(x.s.now()), st.RuleID, st.AgentID}
		var n int64
		if c.Prev.IsZero() {
			tag, err := tx.Exec(ctx, `INSERT INTO alert_rule_state (status, since_ms, window_end_ms, fired_window_end_ms,
				reason, skipped, updated_at, rule_id, agent_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
				ON CONFLICT (rule_id, agent_id) DO NOTHING`, args...)
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
		} else {
			tag, err := tx.Exec(ctx, `UPDATE alert_rule_state SET status = $1, since_ms = $2, window_end_ms = $3,
				fired_window_end_ms = $4, reason = $5, skipped = $6, updated_at = $7
				WHERE rule_id = $8 AND agent_id = $9 AND window_end_ms = $10`, append(args, c.Prev.UnixMilli())...)
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
		}
		if n == 0 {
			return store.ErrConflict
		}
		var trig *time.Time
		if c.Triggered {
			trig = utcPtr(&c.EvaluatedAt)
		}
		if err := affected(tx.Exec(ctx, `UPDATE alert_rules SET last_evaluated_at = $1,
			last_triggered_at = COALESCE($2::timestamptz, last_triggered_at) WHERE id = $3`,
			utc(c.EvaluatedAt), trig, st.RuleID)); err != nil {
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
	tx pgx.Tx
}

func (t alertTx) AddEvent(ctx context.Context, e store.AlertEvent) (store.AlertEvent, error) {
	if err := store.ValidateAlertEvent(e); err != nil {
		return e, err
	}
	if e.ID == "" {
		e.ID = store.NewID("evt_")
	}
	e.CreatedAt = utc(t.s.now())
	_, err := t.tx.Exec(ctx, `INSERT INTO alert_events (id, rule_id, rule_name, agent_id, kind, window_start_ms,
		window_end_ms, complete, payload, created_at, origin_rule_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $2)`,
		e.ID, e.RuleID, e.RuleName, e.AgentID, e.Kind, e.WindowStart.UnixMilli(), e.WindowEnd.UnixMilli(), e.Complete,
		e.Payload, e.CreatedAt)
	return e, mapErr(err)
}

func (x alertStates) Events(ctx context.Context, ruleID string) ([]store.AlertEvent, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT id, COALESCE(rule_id, ''), rule_name, agent_id, kind, window_start_ms,
		window_end_ms, complete, payload, created_at FROM alert_events WHERE origin_rule_id = $1
		ORDER BY window_end_ms, agent_id`, ruleID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.AlertEvent
	for rows.Next() {
		var e store.AlertEvent
		var start, end int64
		if err := rows.Scan(&e.ID, &e.RuleID, &e.RuleName, &e.AgentID, &e.Kind, &start, &end, &e.Complete, &e.Payload, &e.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		e.WindowStart, e.WindowEnd, e.CreatedAt = store.TimeOrZero(start), store.TimeOrZero(end), utc(e.CreatedAt)
		out = append(out, e)
	}
	return out, mapErr(rows.Err())
}

type alertRuns struct{ s *Store }

const runCols = `id, rule_ids, status, queued_at, started_at, finished_at, triggered, error`

func scanRun(row pgx.Row) (store.AlertRun, error) {
	var r store.AlertRun
	var ids string
	if err := row.Scan(&r.ID, &ids, &r.Status, &r.QueuedAt, &r.StartedAt, &r.FinishedAt, &r.Triggered, &r.Error); err != nil {
		return r, mapErr(err)
	}
	r.QueuedAt, r.StartedAt, r.FinishedAt = utc(r.QueuedAt), utcPtr(r.StartedAt), utcPtr(r.FinishedAt)
	return r, json.Unmarshal([]byte(ids), &r.RuleIDs)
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
	err = x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO alert_runs (id, rule_ids, status, active, queued_at)
			VALUES ($1, $2, 'queued', 1, $3)`, id, string(ids), utc(now))
		return err
	})
	if err != nil {
		return store.AlertRun{}, err
	}
	return x.Get(ctx, id)
}

func (x alertRuns) Get(ctx context.Context, id string) (store.AlertRun, error) {
	return scanRun(x.s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM alert_runs WHERE id = $1`, id))
}

func (x alertRuns) Next(ctx context.Context) (store.AlertRun, error) {
	return scanRun(x.s.pool.QueryRow(ctx, `SELECT `+runCols+` FROM alert_runs WHERE status = 'queued'
		ORDER BY queued_at, id LIMIT 1`))
}

func (x alertRuns) Start(ctx context.Context, id string, now time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE alert_runs SET status = 'running', started_at = $1
			WHERE id = $2 AND status = 'queued'`, utc(now), id))
	})
}

func (x alertRuns) Finish(ctx context.Context, id string, now time.Time, status string, triggered int64, errMsg string) error {
	if err := store.ValidateRunEnd(status); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE alert_runs SET status = $1, active = NULL, finished_at = $2,
			triggered = $3, error = $4 WHERE id = $5 AND status = 'running'`, status, utc(now), triggered, errMsg, id))
	})
}

func (x alertRuns) FailRunning(ctx context.Context, now time.Time, errMsg string) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE alert_runs SET status = 'failed', active = NULL, finished_at = $1,
			triggered = 0, error = $2 WHERE status = 'running'`, utc(now), errMsg)
		n = tag.RowsAffected()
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
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO scheduler_lease (name, holder, expires_ms) VALUES ($1, $2, $3)
			ON CONFLICT (name) DO UPDATE SET holder = EXCLUDED.holder, expires_ms = EXCLUDED.expires_ms
			WHERE scheduler_lease.holder = EXCLUDED.holder OR scheduler_lease.expires_ms <= $4`,
			name, holder, now.Add(ttl).UnixMilli(), now.UnixMilli())
		got = tag.RowsAffected() > 0
		return err
	})
	return got, err
}

func (x lease) Release(ctx context.Context, name, holder string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM scheduler_lease WHERE name = $1 AND holder = $2`, name, holder)
		return err
	})
}

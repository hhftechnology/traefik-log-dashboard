package sqlite

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (s *Store) Outbox() store.Outbox { return outbox{s} }

// EnqueueDeliveries adds an item per enabled destination of e's rule.
func (t alertTx) EnqueueDeliveries(ctx context.Context, e store.AlertEvent) (int, error) {
	if e.ID == "" || e.RuleID == "" {
		return 0, store.ErrInvalid
	}
	rows, err := t.tx.QueryContext(ctx, `SELECT d.id FROM alert_rule_destinations rd
		JOIN alert_destinations d ON d.id = rd.destination_id
		WHERE rd.rule_id = ? AND d.enabled ORDER BY rd.position, d.id`, e.RuleID)
	if err != nil {
		return 0, mapErr(err)
	}
	var dests []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, mapErr(err)
		}
		dests = append(dests, id)
	}
	if err := rows.Close(); err != nil {
		return 0, mapErr(err)
	}
	if err := rows.Err(); err != nil {
		return 0, mapErr(err)
	}
	now := t.s.now().UnixMilli()
	added := 0
	for _, d := range dests {
		res, err := t.tx.ExecContext(ctx, `INSERT INTO delivery_outbox (id, event_id, rule_id, agent_id, window_end_ms,
			destination_id, idempotency_key, state, next_attempt_ms, created_ms, updated_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?) ON CONFLICT DO NOTHING`,
			store.NewID("dlv_"), e.ID, e.RuleID, e.AgentID, e.WindowEnd.UnixMilli(), d,
			store.IdempotencyKey(e.RuleID, e.AgentID, e.WindowEnd, d), now, now, now)
		if err != nil {
			return added, mapErr(err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	return added, nil
}

type outbox struct{ s *Store }

const outboxCols = `id, event_id, rule_id, agent_id, destination_id, window_end_ms, idempotency_key, state, attempts,
	next_attempt_ms, lease_owner, lease_expires_ms, sending, last_error, created_ms, updated_ms`

func scanOutboxItem(row scanner) (store.OutboxItem, error) {
	var it store.OutboxItem
	var end, next, lease, created, updated int64
	if err := row.Scan(&it.ID, &it.EventID, &it.RuleID, &it.AgentID, &it.DestinationID, &end, &it.IdempotencyKey,
		&it.State, &it.Attempts, &next, &it.LeaseOwner, &lease, &it.Sending, &it.LastError, &created, &updated); err != nil {
		return it, mapErr(err)
	}
	it.WindowEnd, it.NextAttemptAt, it.LeaseExpires = store.TimeOrZero(end), store.TimeOrZero(next), store.TimeOrZero(lease)
	it.CreatedAt, it.UpdatedAt = store.TimeOrZero(created), store.TimeOrZero(updated)
	return it, nil
}

// Claim runs in one write transaction. SQLite takes write transactions one
// at a time (BEGIN IMMEDIATE), across processes too, so the guarded
// update below never gives one item to two claimers.
func (x outbox) Claim(ctx context.Context, c store.OutboxClaim) ([]store.ClaimedItem, error) {
	if err := store.ValidateOutboxClaim(c); err != nil {
		return nil, err
	}
	if len(c.Types) == 0 {
		return nil, nil
	}
	now := c.Now.UnixMilli()
	args := []any{now}
	for _, t := range c.Types {
		args = append(args, t)
	}
	args = append(args, c.Limit*4)
	var out []store.ClaimedItem
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		out = out[:0]
		rows, err := tx.QueryContext(ctx, `SELECT o.id, o.destination_id FROM delivery_outbox o
			JOIN alert_destinations d ON d.id = o.destination_id AND d.enabled
			WHERE o.state IN ('pending', 'failed_retryable') AND o.next_attempt_ms <= ?
			AND d.type IN (?`+strings.Repeat(", ?", len(c.Types)-1)+`)
			AND NOT EXISTS (SELECT 1 FROM delivery_outbox f WHERE f.destination_id = o.destination_id AND f.state = 'in_flight')
			ORDER BY o.next_attempt_ms, o.created_ms, o.id LIMIT ?`, args...)
		if err != nil {
			return err
		}
		var ids []string
		seen := map[string]bool{}
		for rows.Next() {
			var id, dest string
			if err := rows.Scan(&id, &dest); err != nil {
				_ = rows.Close()
				return err
			}
			if !seen[dest] && len(ids) < c.Limit {
				seen[dest] = true
				ids = append(ids, id)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			res, err := tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'in_flight', lease_owner = ?,
				lease_expires_ms = ?, sending = 0, updated_ms = ?
				WHERE id = ? AND state IN ('pending', 'failed_retryable')`,
				c.Owner, c.Now.Add(c.Lease).UnixMilli(), now, id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
			ci, err := claimed(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, ci)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func claimed(ctx context.Context, tx *sql.Tx, id string) (store.ClaimedItem, error) {
	var ci store.ClaimedItem
	var err error
	if ci.Item, err = scanOutboxItem(tx.QueryRowContext(ctx, `SELECT `+outboxCols+` FROM delivery_outbox WHERE id = ?`, id)); err != nil {
		return ci, err
	}
	if ci.Destination, err = scanDestination(tx.QueryRowContext(ctx, `SELECT `+destinationCols+`
		FROM alert_destinations WHERE id = ?`, ci.Item.DestinationID)); err != nil {
		return ci, err
	}
	e := &ci.Event
	var start, end int64
	var created string
	if err := tx.QueryRowContext(ctx, `SELECT id, COALESCE(rule_id, ''), rule_name, agent_id, kind, window_start_ms,
		window_end_ms, complete, payload, created_at FROM alert_events WHERE id = ?`, ci.Item.EventID).Scan(
		&e.ID, &e.RuleID, &e.RuleName, &e.AgentID, &e.Kind, &start, &end, &e.Complete, &e.Payload, &created); err != nil {
		return ci, mapErr(err)
	}
	e.WindowStart, e.WindowEnd = store.TimeOrZero(start), store.TimeOrZero(end)
	e.CreatedAt, err = parseTime(created)
	return ci, err
}

func (x outbox) Begin(ctx context.Context, id, owner string, now time.Time) (int, error) {
	var n int
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE delivery_outbox SET sending = 1, attempts = attempts + 1, updated_ms = ?
			WHERE id = ? AND state = 'in_flight' AND lease_owner = ? AND sending = 0 AND lease_expires_ms > ?`,
			now.UnixMilli(), id, owner, now.UnixMilli())
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return store.ErrConflict
		}
		return tx.QueryRowContext(ctx, `SELECT attempts FROM delivery_outbox WHERE id = ?`, id).Scan(&n)
	})
	return n, err
}

func (x outbox) Finish(ctx context.Context, f store.OutboxFinish) error {
	if err := store.ValidateOutboxFinish(f); err != nil {
		return err
	}
	a := f.Attempt
	return x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = ?, next_attempt_ms = ?, lease_owner = '',
			lease_expires_ms = 0, sending = 0, last_error = ?, updated_ms = ?
			WHERE id = ? AND lease_owner = ? AND sending = 1 AND state IN ('in_flight', 'uncertain')`,
			f.State, store.MillisOrZero(f.NextAttemptAt), a.Error, a.FinishedAt.UnixMilli(), f.ID, f.Owner)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return store.ErrConflict
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO delivery_attempts (item_id, attempt, started_ms, finished_ms, outcome,
			status_class, error) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (item_id, attempt) DO UPDATE SET finished_ms = excluded.finished_ms, outcome = excluded.outcome,
			status_class = excluded.status_class, error = excluded.error`,
			f.ID, a.Attempt, a.StartedAt.UnixMilli(), a.FinishedAt.UnixMilli(), a.Outcome, a.StatusClass, a.Error)
		return err
	})
}

func (x outbox) Release(ctx context.Context, owner string, now time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'pending', lease_owner = '', lease_expires_ms = 0,
			updated_ms = ? WHERE state = 'in_flight' AND lease_owner = ? AND sending = 0`, now.UnixMilli(), owner)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

func (x outbox) Sweep(ctx context.Context, now time.Time, maxAge time.Duration) (store.SweepResult, error) {
	var r store.SweepResult
	ms := now.UnixMilli()
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		r = store.SweepResult{}
		count := func(res sql.Result, err error) (int64, error) {
			if err != nil {
				return 0, err
			}
			return res.RowsAffected()
		}
		var err error
		if r.Released, err = count(tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'pending', lease_owner = '',
			lease_expires_ms = 0, updated_ms = ? WHERE state = 'in_flight' AND sending = 0 AND lease_expires_ms <= ?`, ms, ms)); err != nil {
			return err
		}
		// A send began and nobody finished it: the receiver may or may
		// not have the notification. The owner stays, so its late result
		// can still settle the item.
		if _, err = tx.ExecContext(ctx, `INSERT INTO delivery_attempts (item_id, attempt, started_ms, finished_ms, outcome,
			status_class, error) SELECT id, attempts, updated_ms, ?, 'uncertain', 'lease_expired',
			'lease expired while sending' FROM delivery_outbox
			WHERE state = 'in_flight' AND sending = 1 AND lease_expires_ms <= ? AND attempts >= 1
			ON CONFLICT (item_id, attempt) DO NOTHING`, ms, ms); err != nil {
			return err
		}
		if r.Uncertain, err = count(tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'uncertain',
			last_error = 'lease expired while sending', updated_ms = ?
			WHERE state = 'in_flight' AND sending = 1 AND lease_expires_ms <= ?`, ms, ms)); err != nil {
			return err
		}
		var c int64
		for _, q := range []struct{ reason, cond string }{
			{"rule deleted", `NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.id = delivery_outbox.rule_id)`},
			{"destination deleted", `NOT EXISTS (SELECT 1 FROM alert_destinations d WHERE d.id = delivery_outbox.destination_id)`},
			{"destination disabled", `EXISTS (SELECT 1 FROM alert_destinations d WHERE d.id = delivery_outbox.destination_id AND NOT d.enabled)`},
		} {
			if c, err = count(tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'cancelled', last_error = ?,
				updated_ms = ? WHERE state IN ('pending', 'failed_retryable') AND `+q.cond, q.reason, ms)); err != nil {
				return err
			}
			r.Cancelled += c
		}
		if maxAge > 0 {
			if r.Expired, err = count(tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'failed_permanent',
				last_error = 'expired before delivery', updated_ms = ?
				WHERE state IN ('pending', 'failed_retryable') AND created_ms < ?`, ms, now.Add(-maxAge).UnixMilli())); err != nil {
				return err
			}
		}
		return nil
	})
	return r, err
}

func (x outbox) Requeue(ctx context.Context, id string, now time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE delivery_outbox SET state = 'pending', next_attempt_ms = ?,
			lease_owner = '', lease_expires_ms = 0, sending = 0, updated_ms = ? WHERE id = ? AND state = 'uncertain'`,
			now.UnixMilli(), now.UnixMilli(), id))
	})
}

func (x outbox) List(ctx context.Context, q store.OutboxQuery) ([]store.OutboxItem, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	var where []string
	var args []any
	for _, f := range []struct{ col, v string }{{"event_id", q.EventID}, {"rule_id", q.RuleID}, {"state", q.State}} {
		if f.v != "" {
			where = append(where, f.col+" = ?")
			args = append(args, f.v)
		}
	}
	query := `SELECT ` + outboxCols + ` FROM delivery_outbox`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	rows, err := x.s.r.QueryContext(ctx, query+` ORDER BY created_ms, window_end_ms, id LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.OutboxItem
	for rows.Next() {
		it, err := scanOutboxItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, mapErr(rows.Err())
}

func (x outbox) Attempts(ctx context.Context, itemID string) ([]store.DeliveryAttempt, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT item_id, attempt, started_ms, finished_ms, outcome, status_class, error
		FROM delivery_attempts WHERE item_id = ? ORDER BY attempt`, itemID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.DeliveryAttempt
	for rows.Next() {
		var a store.DeliveryAttempt
		var start, end int64
		if err := rows.Scan(&a.ItemID, &a.Attempt, &start, &end, &a.Outcome, &a.StatusClass, &a.Error); err != nil {
			return nil, mapErr(err)
		}
		a.StartedAt, a.FinishedAt = store.TimeOrZero(start), store.TimeOrZero(end)
		out = append(out, a)
	}
	return out, mapErr(rows.Err())
}

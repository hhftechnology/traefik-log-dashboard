package postgres

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (s *Store) Outbox() store.Outbox { return outbox{s} }

// EnqueueDeliveries adds an item per enabled destination of e's rule.
func (t alertTx) EnqueueDeliveries(ctx context.Context, e store.AlertEvent) (int, error) {
	if e.ID == "" || e.RuleID == "" {
		return 0, store.ErrInvalid
	}
	rows, err := t.tx.Query(ctx, `SELECT d.id FROM alert_rule_destinations rd
		JOIN alert_destinations d ON d.id = rd.destination_id
		WHERE rd.rule_id = $1 AND d.enabled ORDER BY rd.position, d.id`, e.RuleID)
	if err != nil {
		return 0, mapErr(err)
	}
	dests, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, mapErr(err)
	}
	now := t.s.now().UnixMilli()
	added := 0
	for _, d := range dests {
		tag, err := t.tx.Exec(ctx, `INSERT INTO delivery_outbox (id, event_id, rule_id, agent_id, window_end_ms,
			destination_id, idempotency_key, state, next_attempt_ms, created_ms, updated_ms)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $8, $8) ON CONFLICT DO NOTHING`,
			store.NewID("dlv_"), e.ID, e.RuleID, e.AgentID, e.WindowEnd.UnixMilli(), d,
			store.IdempotencyKey(e.RuleID, e.AgentID, e.WindowEnd, d), now)
		if err != nil {
			return added, mapErr(err)
		}
		added += int(tag.RowsAffected())
	}
	return added, nil
}

type outbox struct{ s *Store }

const outboxCols = `id, event_id, rule_id, agent_id, destination_id, window_end_ms, idempotency_key, state, attempts,
	next_attempt_ms, lease_owner, lease_expires_ms, sending, last_error, created_ms, updated_ms`

func scanOutboxItem(row pgx.Row) (store.OutboxItem, error) {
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

// Claim locks candidate rows with FOR UPDATE SKIP LOCKED, so concurrent
// claimers pass over each other's rows, and takes a transaction-scoped
// advisory lock per destination before it re-checks that the destination
// has nothing in flight: a destination is claimed by one transaction at a
// time. The partial unique index on in-flight destinations backs both up.
func (x outbox) Claim(ctx context.Context, c store.OutboxClaim) ([]store.ClaimedItem, error) {
	if err := store.ValidateOutboxClaim(c); err != nil {
		return nil, err
	}
	if len(c.Types) == 0 {
		return nil, nil
	}
	now := c.Now.UnixMilli()
	var out []store.ClaimedItem
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		out = out[:0]
		rows, err := tx.Query(ctx, `SELECT o.id, o.destination_id FROM delivery_outbox o
			JOIN alert_destinations d ON d.id = o.destination_id AND d.enabled
			WHERE o.state IN ('pending', 'failed_retryable') AND o.next_attempt_ms <= $1 AND d.type = ANY($2)
			AND NOT EXISTS (SELECT 1 FROM delivery_outbox f WHERE f.destination_id = o.destination_id AND f.state = 'in_flight')
			ORDER BY o.next_attempt_ms, o.created_ms, o.id LIMIT $3 FOR UPDATE OF o SKIP LOCKED`,
			now, c.Types, c.Limit*4)
		if err != nil {
			return err
		}
		type cand struct{ id, dest string }
		cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (cand, error) {
			var k cand
			return k, r.Scan(&k.id, &k.dest)
		})
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, k := range cands {
			if len(out) >= c.Limit {
				break
			}
			if seen[k.dest] {
				continue
			}
			seen[k.dest] = true
			var locked bool
			if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('tld-delivery:' || $1, 0))`,
				k.dest).Scan(&locked); err != nil {
				return err
			}
			if !locked {
				continue
			}
			// A fresh statement sees what a claimer that held the lock
			// before committed.
			tag, err := tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'in_flight', lease_owner = $1,
				lease_expires_ms = $2, sending = false, updated_ms = $3
				WHERE id = $4 AND state IN ('pending', 'failed_retryable')
				AND NOT EXISTS (SELECT 1 FROM delivery_outbox f WHERE f.destination_id = $5 AND f.state = 'in_flight')`,
				c.Owner, c.Now.Add(c.Lease).UnixMilli(), now, k.id, k.dest)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			ci, err := claimed(ctx, tx, k.id)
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

func claimed(ctx context.Context, tx pgx.Tx, id string) (store.ClaimedItem, error) {
	var ci store.ClaimedItem
	var err error
	if ci.Item, err = scanOutboxItem(tx.QueryRow(ctx, `SELECT `+outboxCols+` FROM delivery_outbox WHERE id = $1`, id)); err != nil {
		return ci, err
	}
	if ci.Destination, err = scanDestination(tx.QueryRow(ctx, `SELECT `+destinationCols+`
		FROM alert_destinations WHERE id = $1`, ci.Item.DestinationID)); err != nil {
		return ci, err
	}
	e := &ci.Event
	var start, end int64
	if err := tx.QueryRow(ctx, `SELECT id, COALESCE(rule_id, ''), rule_name, agent_id, kind, window_start_ms,
		window_end_ms, complete, payload, created_at FROM alert_events WHERE id = $1`, ci.Item.EventID).Scan(
		&e.ID, &e.RuleID, &e.RuleName, &e.AgentID, &e.Kind, &start, &end, &e.Complete, &e.Payload, &e.CreatedAt); err != nil {
		return ci, mapErr(err)
	}
	e.WindowStart, e.WindowEnd, e.CreatedAt = store.TimeOrZero(start), store.TimeOrZero(end), utc(e.CreatedAt)
	return ci, nil
}

func (x outbox) Begin(ctx context.Context, id, owner string, now time.Time) (int, error) {
	var n int
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE delivery_outbox SET sending = true, attempts = attempts + 1, updated_ms = $1
			WHERE id = $2 AND state = 'in_flight' AND lease_owner = $3 AND NOT sending AND lease_expires_ms > $1
			RETURNING attempts`, now.UnixMilli(), id, owner).Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ErrConflict
		}
		return err
	})
	return n, err
}

func (x outbox) Finish(ctx context.Context, f store.OutboxFinish) error {
	if err := store.ValidateOutboxFinish(f); err != nil {
		return err
	}
	a := f.Attempt
	return x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE delivery_outbox SET state = $1, next_attempt_ms = $2, lease_owner = '',
			lease_expires_ms = 0, sending = false, last_error = $3, updated_ms = $4
			WHERE id = $5 AND lease_owner = $6 AND sending AND state IN ('in_flight', 'uncertain')`,
			f.State, store.MillisOrZero(f.NextAttemptAt), a.Error, a.FinishedAt.UnixMilli(), f.ID, f.Owner)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return store.ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO delivery_attempts (item_id, attempt, started_ms, finished_ms, outcome,
			status_class, error) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (item_id, attempt) DO UPDATE SET finished_ms = excluded.finished_ms, outcome = excluded.outcome,
			status_class = excluded.status_class, error = excluded.error`,
			f.ID, a.Attempt, a.StartedAt.UnixMilli(), a.FinishedAt.UnixMilli(), a.Outcome, a.StatusClass, a.Error)
		return err
	})
}

func (x outbox) Release(ctx context.Context, owner string, now time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'pending', lease_owner = '', lease_expires_ms = 0,
			updated_ms = $1 WHERE state = 'in_flight' AND lease_owner = $2 AND NOT sending`, now.UnixMilli(), owner)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

func (x outbox) Sweep(ctx context.Context, now time.Time, maxAge time.Duration) (store.SweepResult, error) {
	var r store.SweepResult
	ms := now.UnixMilli()
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		r = store.SweepResult{}
		count := func(tag pgconn.CommandTag, err error) (int64, error) { return tag.RowsAffected(), err }
		var err error
		if r.Released, err = count(tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'pending', lease_owner = '',
			lease_expires_ms = 0, updated_ms = $1 WHERE state = 'in_flight' AND NOT sending AND lease_expires_ms <= $1`, ms)); err != nil {
			return err
		}
		// A send began and nobody finished it: the receiver may or may
		// not have the notification. The owner stays, so its late result
		// can still settle the item.
		if _, err = tx.Exec(ctx, `INSERT INTO delivery_attempts (item_id, attempt, started_ms, finished_ms, outcome,
			status_class, error) SELECT id, attempts, updated_ms, $1, 'uncertain', 'lease_expired',
			'lease expired while sending' FROM delivery_outbox
			WHERE state = 'in_flight' AND sending AND lease_expires_ms <= $1 AND attempts >= 1
			ON CONFLICT (item_id, attempt) DO NOTHING`, ms); err != nil {
			return err
		}
		if r.Uncertain, err = count(tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'uncertain',
			last_error = 'lease expired while sending', updated_ms = $1
			WHERE state = 'in_flight' AND sending AND lease_expires_ms <= $1`, ms)); err != nil {
			return err
		}
		var c int64
		for _, q := range []struct{ reason, cond string }{
			{"rule deleted", `NOT EXISTS (SELECT 1 FROM alert_rules r WHERE r.id = delivery_outbox.rule_id)`},
			{"destination deleted", `NOT EXISTS (SELECT 1 FROM alert_destinations d WHERE d.id = delivery_outbox.destination_id)`},
			{"destination disabled", `EXISTS (SELECT 1 FROM alert_destinations d WHERE d.id = delivery_outbox.destination_id AND NOT d.enabled)`},
		} {
			if c, err = count(tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'cancelled', last_error = $1,
				updated_ms = $2 WHERE state IN ('pending', 'failed_retryable') AND `+q.cond, q.reason, ms)); err != nil {
				return err
			}
			r.Cancelled += c
		}
		if maxAge > 0 {
			if r.Expired, err = count(tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'failed_permanent',
				last_error = 'expired before delivery', updated_ms = $1
				WHERE state IN ('pending', 'failed_retryable') AND created_ms < $2`, ms, now.Add(-maxAge).UnixMilli())); err != nil {
				return err
			}
		}
		return nil
	})
	return r, err
}

func (x outbox) Requeue(ctx context.Context, id string, now time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE delivery_outbox SET state = 'pending', next_attempt_ms = $1,
			lease_owner = '', lease_expires_ms = 0, sending = false, updated_ms = $1 WHERE id = $2 AND state = 'uncertain'`,
			now.UnixMilli(), id))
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
			args = append(args, f.v)
			where = append(where, f.col+" = $"+strconv.Itoa(len(args)))
		}
	}
	query := `SELECT ` + outboxCols + ` FROM delivery_outbox`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	args = append(args, q.Limit)
	rows, err := x.s.pool.Query(ctx, query+` ORDER BY created_ms, window_end_ms, id LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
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
	rows, err := x.s.pool.Query(ctx, `SELECT item_id, attempt, started_ms, finished_ms, outcome, status_class, error
		FROM delivery_attempts WHERE item_id = $1 ORDER BY attempt`, itemID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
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

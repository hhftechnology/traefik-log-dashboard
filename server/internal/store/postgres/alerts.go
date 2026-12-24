package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// affected returns ErrNoRows when a statement changed no row.
func affected(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

type destinations struct{ s *Store }

const destinationCols = `id, name, type, url, enabled, description, chat_id, secret_key_id, target, created_at, updated_at`

func scanDestination(row pgx.Row) (store.Destination, error) {
	var d store.Destination
	err := row.Scan(&d.ID, &d.Name, &d.Type, &d.URL, &d.Enabled, &d.Description, &d.ChatID, &d.SecretKeyID, &d.Target, &d.CreatedAt, &d.UpdatedAt)
	d.CreatedAt, d.UpdatedAt = utc(d.CreatedAt), utc(d.UpdatedAt)
	return d, err
}

func (x destinations) List(ctx context.Context) ([]store.Destination, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT `+destinationCols+` FROM alert_destinations ORDER BY created_at, id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Destination
	for rows.Next() {
		d, err := scanDestination(rows)
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, d)
	}
	return out, mapErr(rows.Err())
}

func (x destinations) Get(ctx context.Context, id string) (store.Destination, error) {
	d, err := scanDestination(x.s.pool.QueryRow(ctx, `SELECT `+destinationCols+` FROM alert_destinations WHERE id = $1`, id))
	return d, mapErr(err)
}

func (x destinations) Create(ctx context.Context, in store.DestinationInput) (store.Destination, error) {
	if err := store.ValidateDestination(in); err != nil {
		return store.Destination{}, err
	}
	var out store.Destination
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		id, now := in.ID, x.s.now()
		if id == "" {
			id = store.NewID("dst_")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO alert_destinations (`+destinationCols+`)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			id, in.Name, in.Type, in.URL, in.Enabled, in.Description, in.ChatID, in.SecretKeyID, in.Target, now, now); err != nil {
			return err
		}
		var err error
		out, err = scanDestination(tx.QueryRow(ctx, `SELECT `+destinationCols+` FROM alert_destinations WHERE id = $1`, id))
		return err
	})
	return out, err
}

func (x destinations) Update(ctx context.Context, id string, in store.DestinationInput) (store.Destination, error) {
	if err := store.ValidateDestination(in); err != nil {
		return store.Destination{}, err
	}
	var out store.Destination
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		if err := affected(tx.Exec(ctx, `UPDATE alert_destinations SET name = $1, type = $2, url = $3, enabled = $4,
			description = $5, chat_id = $6, secret_key_id = $7, target = $8, updated_at = $9 WHERE id = $10`,
			in.Name, in.Type, in.URL, in.Enabled, in.Description, in.ChatID, in.SecretKeyID, in.Target, x.s.now(), id)); err != nil {
			return err
		}
		var err error
		out, err = scanDestination(tx.QueryRow(ctx, `SELECT `+destinationCols+` FROM alert_destinations WHERE id = $1`, id))
		return err
	})
	return out, err
}

func (x destinations) Delete(ctx context.Context, id string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `DELETE FROM alert_destinations WHERE id = $1`, id))
	})
}

func (x destinations) SecretsNotUnder(ctx context.Context, keyID string) (int, error) {
	var n int
	err := x.s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM alert_destinations WHERE secret_key_id <> '' AND secret_key_id <> $1`,
		keyID).Scan(&n)
	return n, mapErr(err)
}

type rules struct{ s *Store }

const ruleCols = `id, name, description, enabled, COALESCE(agent_id, ''), trigger_type, interval, schedule_time_utc,
	snapshot_window_minutes, condition_operator, last_triggered_at, last_evaluated_at, created_at, updated_at`

// querier is what rules reads through: the pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// loadRules reads the rules matching where (with args) and their
// destinations and parameters, in creation order.
func loadRules(ctx context.Context, q querier, where string, args ...any) ([]store.Rule, error) {
	rows, err := q.Query(ctx, `SELECT `+ruleCols+` FROM alert_rules `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	var out []store.Rule
	index := map[string]int{}
	for rows.Next() {
		var r store.Rule
		var trig, eval *time.Time
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.Enabled, &r.AgentID, &r.TriggerType, &r.Interval,
			&r.ScheduleTimeUTC, &r.SnapshotWindowMinutes, &r.ConditionOperator, &trig, &eval, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		r.LastTriggeredAt, r.LastEvaluatedAt = utcPtr(trig), utcPtr(eval)
		r.CreatedAt, r.UpdatedAt = utc(r.CreatedAt), utc(r.UpdatedAt)
		index[r.ID] = len(out)
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	ids := make([]string, len(out))
	for i, r := range out {
		ids[i] = r.ID
	}

	rows, err = q.Query(ctx, `SELECT rule_id, destination_id FROM alert_rule_destinations
		WHERE rule_id = ANY($1) ORDER BY rule_id, position`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var rid, did string
		if err := rows.Scan(&rid, &did); err != nil {
			rows.Close()
			return nil, err
		}
		if i, ok := index[rid]; ok {
			out[i].DestinationIDs = append(out[i].DestinationIDs, did)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = q.Query(ctx, `SELECT rule_id, parameter, enabled, limit_value, threshold
		FROM alert_rule_parameters WHERE rule_id = ANY($1) ORDER BY rule_id, position`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rid string
		var p store.RuleParameter
		if err := rows.Scan(&rid, &p.Parameter, &p.Enabled, &p.Limit, &p.Threshold); err != nil {
			return nil, err
		}
		if i, ok := index[rid]; ok {
			out[i].Parameters = append(out[i].Parameters, p)
		}
	}
	return out, rows.Err()
}

func (x rules) List(ctx context.Context) ([]store.Rule, error) {
	out, err := loadRules(ctx, x.s.pool, "")
	return out, mapErr(err)
}

func (x rules) Get(ctx context.Context, id string) (store.Rule, error) {
	return one(loadRules(ctx, x.s.pool, "WHERE id = $1", id))
}

func one(out []store.Rule, err error) (store.Rule, error) {
	if err == nil && len(out) == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return store.Rule{}, mapErr(err)
	}
	return out[0], nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// writeRule inserts or replaces the rule row, then its destinations and
// parameters, inside tx.
func writeRule(ctx context.Context, tx pgx.Tx, id string, in store.RuleInput, now time.Time, insert bool) error {
	var err error
	if insert {
		_, err = tx.Exec(ctx, `INSERT INTO alert_rules (id, name, description, enabled, agent_id, trigger_type,
			interval, schedule_time_utc, snapshot_window_minutes, condition_operator, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)`,
			id, in.Name, in.Description, in.Enabled, nullable(in.AgentID), in.TriggerType, in.Interval,
			in.ScheduleTimeUTC, in.SnapshotWindowMinutes, in.ConditionOperator, now)
	} else {
		err = affected(tx.Exec(ctx, `UPDATE alert_rules SET name = $1, description = $2, enabled = $3, agent_id = $4,
			trigger_type = $5, interval = $6, schedule_time_utc = $7, snapshot_window_minutes = $8,
			condition_operator = $9, updated_at = $10 WHERE id = $11`,
			in.Name, in.Description, in.Enabled, nullable(in.AgentID), in.TriggerType, in.Interval,
			in.ScheduleTimeUTC, in.SnapshotWindowMinutes, in.ConditionOperator, now, id))
		if err == nil {
			_, err = tx.Exec(ctx, `DELETE FROM alert_rule_destinations WHERE rule_id = $1`, id)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `DELETE FROM alert_rule_parameters WHERE rule_id = $1`, id)
		}
	}
	if err != nil {
		return err
	}
	for i, d := range in.DestinationIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO alert_rule_destinations (rule_id, destination_id, position)
			VALUES ($1, $2, $3)`, id, d, i); err != nil {
			return fmt.Errorf("destination %s: %w", d, err)
		}
	}
	for i, p := range in.Parameters {
		if _, err := tx.Exec(ctx, `INSERT INTO alert_rule_parameters (rule_id, position, parameter, enabled,
			limit_value, threshold) VALUES ($1, $2, $3, $4, $5, $6)`, id, i, p.Parameter, p.Enabled, p.Limit, p.Threshold); err != nil {
			return err
		}
	}
	return nil
}

func (x rules) save(ctx context.Context, id string, in store.RuleInput, insert bool) (store.Rule, error) {
	in, err := store.NormalizeRule(in)
	if err != nil {
		return store.Rule{}, err
	}
	var out store.Rule
	err = x.s.write(ctx, func(tx pgx.Tx) error {
		if err := writeRule(ctx, tx, id, in, x.s.now(), insert); err != nil {
			return err
		}
		var err error
		out, err = one(loadRules(ctx, tx, "WHERE id = $1", id))
		return err
	})
	return out, err
}

func (x rules) Create(ctx context.Context, in store.RuleInput) (store.Rule, error) {
	return x.save(ctx, store.NewID("rule_"), in, true)
}

func (x rules) Update(ctx context.Context, id string, in store.RuleInput) (store.Rule, error) {
	return x.save(ctx, id, in, false)
}

func (x rules) Delete(ctx context.Context, id string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `DELETE FROM alert_rules WHERE id = $1`, id))
	})
}

func (x rules) MarkEvaluated(ctx context.Context, id string, evaluated time.Time, triggered *time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE alert_rules SET last_evaluated_at = $1,
			last_triggered_at = COALESCE($2::timestamptz, last_triggered_at) WHERE id = $3`,
			utc(evaluated), utcPtr(triggered), id))
	})
}

type history struct{ s *Store }

func (x history) Append(ctx context.Context, d store.Delivery) (store.Delivery, error) {
	if err := store.ValidateDelivery(d); err != nil {
		return d, err
	}
	if d.ID == "" {
		d.ID = store.NewID("dlv_")
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = x.s.now()
	}
	d.CreatedAt = utc(d.CreatedAt)
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO alert_delivery_history (id, rule_id, destination_id, agent_id, status,
			error_message, payload, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			d.ID, nullable(d.RuleID), nullable(d.DestinationID), d.AgentID, d.Status, d.ErrorMessage, d.Payload, d.CreatedAt)
		return err
	})
	return d, err
}

func (x history) List(ctx context.Context, q store.HistoryQuery) ([]store.Delivery, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	rows, err := x.s.pool.Query(ctx, `SELECT id, COALESCE(rule_id, ''), COALESCE(destination_id, ''), agent_id,
		status, error_message, payload, created_at FROM alert_delivery_history
		WHERE ($1::text = '' OR rule_id = $1::text) AND ($2::timestamptz IS NULL OR created_at < $2::timestamptz)
		ORDER BY created_at DESC, id DESC LIMIT $3`, q.RuleID, utcPtr(q.Before), q.Limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Delivery
	for rows.Next() {
		var d store.Delivery
		if err := rows.Scan(&d.ID, &d.RuleID, &d.DestinationID, &d.AgentID, &d.Status, &d.ErrorMessage, &d.Payload, &d.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		d.CreatedAt = utc(d.CreatedAt)
		out = append(out, d)
	}
	return out, mapErr(rows.Err())
}

func (x history) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM alert_delivery_history WHERE created_at < $1`, utc(cutoff))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

type thresholds struct{ s *Store }

func (x thresholds) Get(ctx context.Context, ruleID, agentID string) (store.Threshold, error) {
	out, err := x.query(ctx, `WHERE rule_id = $1 AND agent_id = $2`, ruleID, agentID)
	if err == nil && len(out) == 0 {
		err = mapErr(pgx.ErrNoRows)
	}
	if err != nil {
		return store.Threshold{}, err
	}
	return out[0], nil
}

func (x thresholds) List(ctx context.Context, ruleID string) ([]store.Threshold, error) {
	return x.query(ctx, `WHERE rule_id = $1`, ruleID)
}

func (x thresholds) query(ctx context.Context, where string, args ...any) ([]store.Threshold, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT rule_id, agent_id, breached, updated_at FROM alert_threshold_state `+
		where+` ORDER BY agent_id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Threshold
	for rows.Next() {
		var t store.Threshold
		if err := rows.Scan(&t.RuleID, &t.AgentID, &t.Breached, &t.UpdatedAt); err != nil {
			return nil, mapErr(err)
		}
		t.UpdatedAt = utc(t.UpdatedAt)
		out = append(out, t)
	}
	return out, mapErr(rows.Err())
}

func (x thresholds) Set(ctx context.Context, ruleID, agentID string, breached bool) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO alert_threshold_state (rule_id, agent_id, breached, updated_at)
			VALUES ($1, $2, $3, $4) ON CONFLICT (rule_id, agent_id)
			DO UPDATE SET breached = excluded.breached, updated_at = excluded.updated_at`,
			ruleID, agentID, breached, x.s.now())
		return err
	})
}

type snapshots struct{ s *Store }

func (x snapshots) Put(ctx context.Context, sn store.Snapshot) (store.Snapshot, error) {
	if sn.ID == "" {
		sn.ID = store.NewID("snap_")
	}
	if sn.CreatedAt.IsZero() {
		sn.CreatedAt = x.s.now()
	}
	for _, t := range []*time.Time{&sn.WindowStart, &sn.WindowEnd, &sn.CreatedAt, &sn.ExpiresAt} {
		*t = utc(*t)
	}
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO alert_metric_snapshots (id, rule_id, agent_id, metrics_json,
			window_start, window_end, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			sn.ID, sn.RuleID, sn.AgentID, sn.MetricsJSON, sn.WindowStart, sn.WindowEnd, sn.CreatedAt, sn.ExpiresAt)
		return err
	})
	return sn, err
}

func (x snapshots) ListForRule(ctx context.Context, ruleID string, now time.Time) ([]store.Snapshot, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT id, rule_id, agent_id, metrics_json, window_start, window_end,
		created_at, expires_at FROM alert_metric_snapshots WHERE rule_id = $1 AND expires_at > $2
		ORDER BY window_start DESC, id`, ruleID, utc(now))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Snapshot
	for rows.Next() {
		var sn store.Snapshot
		if err := rows.Scan(&sn.ID, &sn.RuleID, &sn.AgentID, &sn.MetricsJSON, &sn.WindowStart, &sn.WindowEnd,
			&sn.CreatedAt, &sn.ExpiresAt); err != nil {
			return nil, mapErr(err)
		}
		for _, t := range []*time.Time{&sn.WindowStart, &sn.WindowEnd, &sn.CreatedAt, &sn.ExpiresAt} {
			*t = utc(*t)
		}
		out = append(out, sn)
	}
	return out, mapErr(rows.Err())
}

func (x snapshots) PruneExpired(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM alert_metric_snapshots WHERE expires_at <= $1`, utc(now))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type destinations struct{ s *Store }

const destinationCols = `id, name, type, url, enabled, description, chat_id, secret_key_id, target, created_at, updated_at`

func scanDestination(row scanner) (store.Destination, error) {
	var d store.Destination
	var created, updated string
	if err := row.Scan(&d.ID, &d.Name, &d.Type, &d.URL, &d.Enabled, &d.Description, &d.ChatID, &d.SecretKeyID, &d.Target, &created, &updated); err != nil {
		return d, err
	}
	var err error
	if d.CreatedAt, err = parseTime(created); err == nil {
		d.UpdatedAt, err = parseTime(updated)
	}
	return d, err
}

func (x destinations) List(ctx context.Context) ([]store.Destination, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT `+destinationCols+` FROM alert_destinations ORDER BY created_at, id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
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
	d, err := scanDestination(x.s.r.QueryRowContext(ctx, `SELECT `+destinationCols+` FROM alert_destinations WHERE id = ?`, id))
	return d, mapErr(err)
}

func (x destinations) Create(ctx context.Context, in store.DestinationInput) (store.Destination, error) {
	if err := store.ValidateDestination(in); err != nil {
		return store.Destination{}, err
	}
	var out store.Destination
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		id, now := in.ID, fmtTime(x.s.now())
		if id == "" {
			id = store.NewID("dst_")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO alert_destinations (`+destinationCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Name, in.Type, in.URL, in.Enabled, in.Description, in.ChatID, in.SecretKeyID, in.Target, now, now); err != nil {
			return err
		}
		var err error
		out, err = scanDestination(tx.QueryRowContext(ctx, `SELECT `+destinationCols+` FROM alert_destinations WHERE id = ?`, id))
		return err
	})
	return out, err
}

func (x destinations) Update(ctx context.Context, id string, in store.DestinationInput) (store.Destination, error) {
	if err := store.ValidateDestination(in); err != nil {
		return store.Destination{}, err
	}
	var out store.Destination
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		if err := affected(tx.ExecContext(ctx, `UPDATE alert_destinations SET name = ?, type = ?, url = ?, enabled = ?,
			description = ?, chat_id = ?, secret_key_id = ?, target = ?, updated_at = ? WHERE id = ?`,
			in.Name, in.Type, in.URL, in.Enabled, in.Description, in.ChatID, in.SecretKeyID, in.Target, fmtTime(x.s.now()), id)); err != nil {
			return err
		}
		var err error
		out, err = scanDestination(tx.QueryRowContext(ctx, `SELECT `+destinationCols+` FROM alert_destinations WHERE id = ?`, id))
		return err
	})
	return out, err
}

func (x destinations) Delete(ctx context.Context, id string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `DELETE FROM alert_destinations WHERE id = ?`, id))
	})
}

func (x destinations) SecretsNotUnder(ctx context.Context, keyID string) (int, error) {
	var n int
	err := x.s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM alert_destinations WHERE secret_key_id <> '' AND secret_key_id <> ?`,
		keyID).Scan(&n)
	return n, mapErr(err)
}

type rules struct{ s *Store }

const ruleCols = `id, name, description, enabled, COALESCE(agent_id, ''), trigger_type, interval, schedule_time_utc,
	snapshot_window_minutes, condition_operator, last_triggered_at, last_evaluated_at, created_at, updated_at`

// querier is what rules reads through: the reader pool or a write
// transaction.
type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// loadRules reads the rules matching where (with args) and their
// destinations and parameters, in creation order.
func loadRules(ctx context.Context, q querier, where string, args ...any) ([]store.Rule, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+ruleCols+` FROM alert_rules `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	var out []store.Rule
	index := map[string]int{}
	for rows.Next() {
		var r store.Rule
		var trig, eval sql.NullString
		var created, updated string
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.Enabled, &r.AgentID, &r.TriggerType, &r.Interval,
			&r.ScheduleTimeUTC, &r.SnapshotWindowMinutes, &r.ConditionOperator, &trig, &eval, &created, &updated); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if r.LastTriggeredAt, err = parseTimePtr(trig); err == nil {
			if r.LastEvaluatedAt, err = parseTimePtr(eval); err == nil {
				if r.CreatedAt, err = parseTime(created); err == nil {
					r.UpdatedAt, err = parseTime(updated)
				}
			}
		}
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		index[r.ID] = len(out)
		out = append(out, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}

	rows, err = q.QueryContext(ctx, `SELECT rule_id, destination_id FROM alert_rule_destinations ORDER BY rule_id, position`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var rid, did string
		if err := rows.Scan(&rid, &did); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if i, ok := index[rid]; ok {
			out[i].DestinationIDs = append(out[i].DestinationIDs, did)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = q.QueryContext(ctx, `SELECT rule_id, parameter, enabled, limit_value, threshold
		FROM alert_rule_parameters ORDER BY rule_id, position`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var rid string
		var p store.RuleParameter
		var lim sql.NullInt64
		var th sql.NullFloat64
		if err := rows.Scan(&rid, &p.Parameter, &p.Enabled, &lim, &th); err != nil {
			return nil, err
		}
		if lim.Valid {
			p.Limit = &lim.Int64
		}
		if th.Valid {
			p.Threshold = &th.Float64
		}
		if i, ok := index[rid]; ok {
			out[i].Parameters = append(out[i].Parameters, p)
		}
	}
	return out, rows.Err()
}

func (x rules) List(ctx context.Context) ([]store.Rule, error) {
	out, err := loadRules(ctx, x.s.r, "")
	return out, mapErr(err)
}

func (x rules) Get(ctx context.Context, id string) (store.Rule, error) {
	out, err := loadRules(ctx, x.s.r, "WHERE id = ?", id)
	return one(out, err)
}

func one(out []store.Rule, err error) (store.Rule, error) {
	if err == nil && len(out) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return store.Rule{}, mapErr(err)
	}
	return out[0], nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// writeRule inserts or replaces the rule row, then its destinations and
// parameters, inside tx.
func writeRule(ctx context.Context, tx *sql.Tx, id string, in store.RuleInput, now string, insert bool) error {
	var err error
	if insert {
		_, err = tx.ExecContext(ctx, `INSERT INTO alert_rules (id, name, description, enabled, agent_id, trigger_type,
			interval, schedule_time_utc, snapshot_window_minutes, condition_operator, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Name, in.Description, in.Enabled, nullable(in.AgentID), in.TriggerType, in.Interval,
			in.ScheduleTimeUTC, in.SnapshotWindowMinutes, in.ConditionOperator, now, now)
	} else {
		err = affected(tx.ExecContext(ctx, `UPDATE alert_rules SET name = ?, description = ?, enabled = ?, agent_id = ?,
			trigger_type = ?, interval = ?, schedule_time_utc = ?, snapshot_window_minutes = ?,
			condition_operator = ?, updated_at = ? WHERE id = ?`,
			in.Name, in.Description, in.Enabled, nullable(in.AgentID), in.TriggerType, in.Interval,
			in.ScheduleTimeUTC, in.SnapshotWindowMinutes, in.ConditionOperator, now, id))
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM alert_rule_destinations WHERE rule_id = ?`, id)
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM alert_rule_parameters WHERE rule_id = ?`, id)
		}
	}
	if err != nil {
		return err
	}
	for i, d := range in.DestinationIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO alert_rule_destinations (rule_id, destination_id, position)
			VALUES (?, ?, ?)`, id, d, i); err != nil {
			return fmt.Errorf("destination %s: %w", d, err)
		}
	}
	for i, p := range in.Parameters {
		if _, err := tx.ExecContext(ctx, `INSERT INTO alert_rule_parameters (rule_id, position, parameter, enabled,
			limit_value, threshold) VALUES (?, ?, ?, ?, ?, ?)`, id, i, p.Parameter, p.Enabled, p.Limit, p.Threshold); err != nil {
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
	err = x.s.write(ctx, func(tx *sql.Tx) error {
		if err := writeRule(ctx, tx, id, in, fmtTime(x.s.now()), insert); err != nil {
			return err
		}
		var err error
		out, err = one(loadRules(ctx, tx, "WHERE id = ?", id))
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
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ?`, id))
	})
}

func (x rules) MarkEvaluated(ctx context.Context, id string, evaluated time.Time, triggered *time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE alert_rules SET last_evaluated_at = ?,
			last_triggered_at = COALESCE(?, last_triggered_at) WHERE id = ?`,
			fmtTime(evaluated), fmtTimePtr(triggered), id))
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
	d.CreatedAt = d.CreatedAt.UTC().Truncate(time.Microsecond)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_delivery_history (id, rule_id, destination_id, agent_id, status,
			error_message, payload, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, nullable(d.RuleID), nullable(d.DestinationID), d.AgentID, d.Status, d.ErrorMessage, d.Payload, fmtTime(d.CreatedAt))
		return err
	})
	return d, err
}

func (x history) List(ctx context.Context, q store.HistoryQuery) ([]store.Delivery, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	before := ""
	if q.Before != nil {
		before = fmtTime(*q.Before)
	}
	rows, err := x.s.r.QueryContext(ctx, `SELECT id, COALESCE(rule_id, ''), COALESCE(destination_id, ''), agent_id,
		status, error_message, payload, created_at FROM alert_delivery_history
		WHERE (? = '' OR rule_id = ?) AND (? = '' OR created_at < ?)
		ORDER BY created_at DESC, id DESC LIMIT ?`, q.RuleID, q.RuleID, before, before, q.Limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.Delivery
	for rows.Next() {
		var d store.Delivery
		var created string
		if err := rows.Scan(&d.ID, &d.RuleID, &d.DestinationID, &d.AgentID, &d.Status, &d.ErrorMessage, &d.Payload, &created); err != nil {
			return nil, mapErr(err)
		}
		if d.CreatedAt, err = parseTime(created); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, d)
	}
	return out, mapErr(rows.Err())
}

func (x history) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM alert_delivery_history WHERE created_at < ?`, fmtTime(cutoff))
		if err == nil {
			n, err = res.RowsAffected()
		}
		return err
	})
	return n, err
}

type thresholds struct{ s *Store }

func (x thresholds) Get(ctx context.Context, ruleID, agentID string) (store.Threshold, error) {
	out, err := x.query(ctx, `WHERE rule_id = ? AND agent_id = ?`, ruleID, agentID)
	if err == nil && len(out) == 0 {
		err = mapErr(sql.ErrNoRows)
	}
	if err != nil {
		return store.Threshold{}, err
	}
	return out[0], nil
}

func (x thresholds) List(ctx context.Context, ruleID string) ([]store.Threshold, error) {
	return x.query(ctx, `WHERE rule_id = ?`, ruleID)
}

func (x thresholds) query(ctx context.Context, where string, args ...any) ([]store.Threshold, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT rule_id, agent_id, breached, updated_at FROM alert_threshold_state `+
		where+` ORDER BY agent_id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.Threshold
	for rows.Next() {
		var t store.Threshold
		var updated string
		if err := rows.Scan(&t.RuleID, &t.AgentID, &t.Breached, &updated); err != nil {
			return nil, mapErr(err)
		}
		if t.UpdatedAt, err = parseTime(updated); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, t)
	}
	return out, mapErr(rows.Err())
}

func (x thresholds) Set(ctx context.Context, ruleID, agentID string, breached bool) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_threshold_state (rule_id, agent_id, breached, updated_at)
			VALUES (?, ?, ?, ?) ON CONFLICT (rule_id, agent_id)
			DO UPDATE SET breached = excluded.breached, updated_at = excluded.updated_at`,
			ruleID, agentID, breached, fmtTime(x.s.now()))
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
		*t = t.UTC().Truncate(time.Microsecond)
	}
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_metric_snapshots (id, rule_id, agent_id, metrics_json,
			window_start, window_end, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			sn.ID, sn.RuleID, sn.AgentID, sn.MetricsJSON, fmtTime(sn.WindowStart), fmtTime(sn.WindowEnd),
			fmtTime(sn.CreatedAt), fmtTime(sn.ExpiresAt))
		return err
	})
	return sn, err
}

func (x snapshots) ListForRule(ctx context.Context, ruleID string, now time.Time) ([]store.Snapshot, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT id, rule_id, agent_id, metrics_json, window_start, window_end,
		created_at, expires_at FROM alert_metric_snapshots WHERE rule_id = ? AND expires_at > ?
		ORDER BY window_start DESC, id`, ruleID, fmtTime(now))
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.Snapshot
	for rows.Next() {
		var sn store.Snapshot
		var ts [4]string
		if err := rows.Scan(&sn.ID, &sn.RuleID, &sn.AgentID, &sn.MetricsJSON, &ts[0], &ts[1], &ts[2], &ts[3]); err != nil {
			return nil, mapErr(err)
		}
		for i, dst := range []*time.Time{&sn.WindowStart, &sn.WindowEnd, &sn.CreatedAt, &sn.ExpiresAt} {
			if *dst, err = parseTime(ts[i]); err != nil {
				return nil, mapErr(err)
			}
		}
		out = append(out, sn)
	}
	return out, mapErr(rows.Err())
}

func (x snapshots) PruneExpired(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM alert_metric_snapshots WHERE expires_at <= ?`, fmtTime(now))
		if err == nil {
			n, err = res.RowsAffected()
		}
		return err
	})
	return n, err
}

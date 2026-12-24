package sqlite

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (s *Store) AlertHistory() store.AlertHistory { return alertHistory{s} }

type alertHistory struct{ s *Store }

// historyWhere filters events by agent and interval. ok is false when the
// agent list is empty, so nothing matches.
func historyWhere(agents []string, from, to time.Time) (where []string, args []any, ok bool) {
	if agents != nil {
		if len(agents) == 0 {
			return nil, nil, false
		}
		where = append(where, `e.agent_id IN (?`+strings.Repeat(", ?", len(agents)-1)+`)`)
		for _, a := range agents {
			args = append(args, a)
		}
	}
	if !from.IsZero() {
		where = append(where, `e.created_at >= ?`)
		args = append(args, fmtTime(from))
	}
	if !to.IsZero() {
		where = append(where, `e.created_at < ?`)
		args = append(args, fmtTime(to))
	}
	return where, args, true
}

func whereSQL(where []string) string {
	if len(where) == 0 {
		return ""
	}
	return ` WHERE ` + strings.Join(where, " AND ")
}

func (x alertHistory) List(ctx context.Context, q store.AlertHistoryQuery) ([]store.AlertHistoryEntry, error) {
	if err := store.ValidateAlertHistoryQuery(&q); err != nil {
		return nil, err
	}
	where, args, ok := historyWhere(q.AgentIDs, q.From, q.To)
	if !ok {
		return nil, nil
	}
	if q.RuleID != "" {
		where = append(where, `e.origin_rule_id = ?`)
		args = append(args, q.RuleID)
	}
	if q.DestinationType != "" {
		where = append(where, `EXISTS (SELECT 1 FROM delivery_outbox t JOIN alert_destinations d ON d.id = t.destination_id
			WHERE t.event_id = e.id AND d.type = ?)`)
		args = append(args, q.DestinationType)
	}
	if c := q.After; c != nil {
		at := fmtTime(c.CreatedAt)
		where = append(where, `(e.created_at < ? OR (e.created_at = ? AND e.id < ?))`)
		args = append(args, at, at, c.ID)
	}
	query := `SELECT e.id, COALESCE(e.rule_id, ''), e.rule_name, e.agent_id, e.kind, e.window_start_ms, e.window_end_ms,
		e.complete, e.payload, e.created_at, e.origin_rule_id, ` + store.HistoryStatusSQL + ` AS status
		FROM alert_events e LEFT JOIN delivery_outbox o ON o.event_id = e.id` + whereSQL(where) + `
		GROUP BY e.id`
	if q.Status != "" {
		query += ` HAVING status = ?`
		args = append(args, q.Status)
	}
	query += ` ORDER BY e.created_at DESC, e.id DESC LIMIT ?`
	args = append(args, q.Limit)
	rows, err := x.s.r.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	var out []store.AlertHistoryEntry
	index := map[string]int{}
	for rows.Next() {
		var h store.AlertHistoryEntry
		e := &h.Event
		var start, end int64
		var created string
		if err := rows.Scan(&e.ID, &e.RuleID, &e.RuleName, &e.AgentID, &e.Kind, &start, &end, &e.Complete, &e.Payload,
			&created, &h.OriginRuleID, &h.Status); err != nil {
			_ = rows.Close()
			return nil, mapErr(err)
		}
		e.WindowStart, e.WindowEnd = store.TimeOrZero(start), store.TimeOrZero(end)
		if e.CreatedAt, err = parseTime(created); err != nil {
			_ = rows.Close()
			return nil, mapErr(err)
		}
		index[e.ID] = len(out)
		out = append(out, h)
	}
	if err := rows.Close(); err != nil {
		return nil, mapErr(err)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]any, 0, len(out))
	for _, h := range out {
		ids = append(ids, h.Event.ID)
	}
	// Items in the rule's destination order; a deleted rule or destination
	// leaves its items last, in creation order.
	drows, err := x.s.r.QueryContext(ctx, `SELECT o.event_id, o.id, o.destination_id, d.id IS NOT NULL,
		COALESCE(d.name, ''), COALESCE(d.type, ''), COALESCE(d.target, ''), o.state, o.attempts, o.last_error, o.updated_ms,
		COALESCE((SELECT a.outcome FROM delivery_attempts a WHERE a.item_id = o.id ORDER BY a.attempt DESC LIMIT 1), ''),
		COALESCE((SELECT a.status_class FROM delivery_attempts a WHERE a.item_id = o.id ORDER BY a.attempt DESC LIMIT 1), '')
		FROM delivery_outbox o
		LEFT JOIN alert_destinations d ON d.id = o.destination_id
		LEFT JOIN alert_rule_destinations rd ON rd.rule_id = o.rule_id AND rd.destination_id = o.destination_id
		WHERE o.event_id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)
		ORDER BY o.event_id, rd.position IS NULL, rd.position, o.created_ms, o.id`, ids...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = drows.Close() }()
	for drows.Next() {
		var ev string
		var d store.HistoryDelivery
		var updated int64
		if err := drows.Scan(&ev, &d.ItemID, &d.DestinationID, &d.DestinationFound, &d.DestinationName, &d.DestinationType,
			&d.Target, &d.State, &d.Attempts, &d.LastError, &updated, &d.LastOutcome, &d.LastStatusClass); err != nil {
			return nil, mapErr(err)
		}
		d.UpdatedAt = store.TimeOrZero(updated)
		if i, ok := index[ev]; ok {
			out[i].Deliveries = append(out[i].Deliveries, d)
		}
	}
	return out, mapErr(drows.Err())
}

func (x alertHistory) Stats(ctx context.Context, q store.AlertHistoryStatsQuery) (store.AlertHistoryStats, error) {
	var st store.AlertHistoryStats
	if q.To.IsZero() || (!q.From.IsZero() && !q.From.Before(q.To)) {
		return st, store.ErrInvalid
	}
	// Events are read from the earlier of From and Since, so one pass
	// counts both the interval and the last 24 hours.
	lower := q.From
	if !q.Since.IsZero() && (lower.IsZero() || q.Since.Before(lower)) {
		lower = q.Since
	}
	if q.From.IsZero() {
		lower = time.Time{}
	}
	where, args, ok := historyWhere(q.AgentIDs, lower, q.To)
	if !ok {
		return st, nil
	}
	inRange, recent := `1`, `0`
	var sel []any
	if !q.From.IsZero() {
		inRange = `MAX(CASE WHEN e.created_at >= ? THEN 1 ELSE 0 END)`
		sel = append(sel, fmtTime(q.From))
	}
	if !q.Since.IsZero() {
		recent = `MAX(CASE WHEN e.created_at >= ? THEN 1 ELSE 0 END)`
		sel = append(sel, fmtTime(q.Since))
	}
	rows, err := x.s.r.QueryContext(ctx, `SELECT status, SUM(in_range), SUM(recent) FROM (
		SELECT `+store.HistoryStatusSQL+` AS status, `+inRange+` AS in_range, `+recent+` AS recent
		FROM alert_events e LEFT JOIN delivery_outbox o ON o.event_id = e.id`+whereSQL(where)+`
		GROUP BY e.id) AS h GROUP BY status`, append(sel, args...)...)
	if err != nil {
		return st, mapErr(err)
	}
	for rows.Next() {
		var status string
		var n, r int64
		if err := rows.Scan(&status, &n, &r); err != nil {
			_ = rows.Close()
			return st, mapErr(err)
		}
		st.Add(status, n)
		st.Last24h += r
	}
	if err := rows.Close(); err != nil {
		return st, mapErr(err)
	}
	if err := rows.Err(); err != nil {
		return st, mapErr(err)
	}
	where, args, _ = historyWhere(q.AgentIDs, q.From, q.To)
	drows, err := x.s.r.QueryContext(ctx, `SELECT o.state, COUNT(*) FROM delivery_outbox o
		JOIN alert_events e ON e.id = o.event_id`+whereSQL(where)+` GROUP BY o.state`, args...)
	if err != nil {
		return st, mapErr(err)
	}
	defer func() { _ = drows.Close() }()
	for drows.Next() {
		var state string
		var n int64
		if err := drows.Scan(&state, &n); err != nil {
			return st, mapErr(err)
		}
		st.Deliveries.Add(state, n)
	}
	return st, mapErr(drows.Err())
}

// Prune deletes in one write transaction; the cascade removes the items
// and their attempts.
func (x alertHistory) Prune(ctx context.Context, before time.Time, limit int) (int, error) {
	if limit <= 0 {
		return 0, store.ErrInvalid
	}
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM alert_events WHERE id IN (
			SELECT e.id FROM alert_events e WHERE e.created_at < ?
			AND NOT EXISTS (SELECT 1 FROM delivery_outbox o WHERE o.event_id = e.id
				AND o.state IN ('pending', 'in_flight', 'failed_retryable'))
			ORDER BY e.created_at, e.id LIMIT ?)`, fmtTime(before), limit)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), mapErr(err)
}

package postgres

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func (s *Store) AlertHistory() store.AlertHistory { return alertHistory{s} }

type alertHistory struct{ s *Store }

// sqlArgs collects query arguments and names their placeholders.
type sqlArgs []any

func (a *sqlArgs) add(v any) string {
	*a = append(*a, v)
	return "$" + strconv.Itoa(len(*a))
}

// historyWhere filters events by agent and interval. ok is false when the
// agent list is empty, so nothing matches.
func historyWhere(args *sqlArgs, agents []string, from, to time.Time) (where []string, ok bool) {
	if agents != nil {
		if len(agents) == 0 {
			return nil, false
		}
		where = append(where, `e.agent_id = ANY(`+args.add(agents)+`::text[])`)
	}
	if !from.IsZero() {
		where = append(where, `e.created_at >= `+args.add(from.UTC()))
	}
	if !to.IsZero() {
		where = append(where, `e.created_at < `+args.add(to.UTC()))
	}
	return where, true
}

// historyStatusLateral joins each event e to its history status s.status.
const historyStatusLateral = `CROSS JOIN LATERAL (SELECT ` + store.HistoryStatusSQL + ` AS status
	FROM delivery_outbox o WHERE o.event_id = e.id) AS s`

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
	var args sqlArgs
	where, ok := historyWhere(&args, q.AgentIDs, q.From, q.To)
	if !ok {
		return nil, nil
	}
	if q.RuleID != "" {
		where = append(where, `e.origin_rule_id = `+args.add(q.RuleID))
	}
	if q.DestinationType != "" {
		where = append(where, `EXISTS (SELECT 1 FROM delivery_outbox t JOIN alert_destinations d ON d.id = t.destination_id
			WHERE t.event_id = e.id AND d.type = `+args.add(q.DestinationType)+`)`)
	}
	if c := q.After; c != nil {
		at := args.add(c.CreatedAt.UTC())
		where = append(where, `(e.created_at < `+at+` OR (e.created_at = `+at+` AND e.id < `+args.add(c.ID)+`))`)
	}
	// The status comes from a lateral aggregate over the event's own items,
	// so the list walks the events in index order and stops after a page;
	// EXISTS subqueries were planned as hashes over every item instead.
	query := `SELECT e.id, COALESCE(e.rule_id, ''), e.rule_name, e.agent_id, e.kind, e.window_start_ms, e.window_end_ms,
		e.complete, e.payload, e.created_at, e.origin_rule_id, s.status
		FROM alert_events e ` + historyStatusLateral
	if q.Status != "" {
		where = append(where, `s.status = `+args.add(q.Status))
	}
	query += whereSQL(where) + ` ORDER BY e.created_at DESC, e.id DESC LIMIT ` + args.add(q.Limit)
	rows, err := x.s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	var out []store.AlertHistoryEntry
	index := map[string]int{}
	for rows.Next() {
		var h store.AlertHistoryEntry
		e := &h.Event
		var start, end int64
		if err := rows.Scan(&e.ID, &e.RuleID, &e.RuleName, &e.AgentID, &e.Kind, &start, &end, &e.Complete, &e.Payload,
			&e.CreatedAt, &h.OriginRuleID, &h.Status); err != nil {
			rows.Close()
			return nil, mapErr(err)
		}
		e.WindowStart, e.WindowEnd, e.CreatedAt = store.TimeOrZero(start), store.TimeOrZero(end), utc(e.CreatedAt)
		index[e.ID] = len(out)
		out = append(out, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(out))
	for _, h := range out {
		ids = append(ids, h.Event.ID)
	}
	// Items in the rule's destination order; a deleted rule or destination
	// leaves its items last, in creation order.
	drows, err := x.s.pool.Query(ctx, `SELECT o.event_id, o.id, o.destination_id, d.id IS NOT NULL,
		COALESCE(d.name, ''), COALESCE(d.type, ''), COALESCE(d.target, ''), o.state, o.attempts, o.last_error, o.updated_ms,
		COALESCE((SELECT a.outcome FROM delivery_attempts a WHERE a.item_id = o.id ORDER BY a.attempt DESC LIMIT 1), ''),
		COALESCE((SELECT a.status_class FROM delivery_attempts a WHERE a.item_id = o.id ORDER BY a.attempt DESC LIMIT 1), '')
		FROM delivery_outbox o
		LEFT JOIN alert_destinations d ON d.id = o.destination_id
		LEFT JOIN alert_rule_destinations rd ON rd.rule_id = o.rule_id AND rd.destination_id = o.destination_id
		WHERE o.event_id = ANY($1::text[])
		ORDER BY o.event_id, rd.position IS NULL, rd.position, o.created_ms, o.id`, ids)
	if err != nil {
		return nil, mapErr(err)
	}
	defer drows.Close()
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
	var args sqlArgs
	inRange, recent := `1`, `0`
	if !q.From.IsZero() {
		inRange = `CASE WHEN e.created_at >= ` + args.add(q.From.UTC()) + ` THEN 1 ELSE 0 END`
	}
	if !q.Since.IsZero() {
		recent = `CASE WHEN e.created_at >= ` + args.add(q.Since.UTC()) + ` THEN 1 ELSE 0 END`
	}
	where, ok := historyWhere(&args, q.AgentIDs, lower, q.To)
	if !ok {
		return st, nil
	}
	rows, err := x.s.pool.Query(ctx, `SELECT s.status, SUM(`+inRange+`)::bigint, SUM(`+recent+`)::bigint
		FROM alert_events e `+historyStatusLateral+whereSQL(where)+` GROUP BY s.status`, args...)
	if err != nil {
		return st, mapErr(err)
	}
	for rows.Next() {
		var status string
		var n, r int64
		if err := rows.Scan(&status, &n, &r); err != nil {
			rows.Close()
			return st, mapErr(err)
		}
		st.Add(status, n)
		st.Last24h += r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, mapErr(err)
	}
	args = nil
	where, _ = historyWhere(&args, q.AgentIDs, q.From, q.To)
	drows, err := x.s.pool.Query(ctx, `SELECT o.state, COUNT(*) FROM delivery_outbox o
		JOIN alert_events e ON e.id = o.event_id`+whereSQL(where)+` GROUP BY o.state`, args...)
	if err != nil {
		return st, mapErr(err)
	}
	defer drows.Close()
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

// Prune deletes in one transaction; the cascade removes the items and
// their attempts.
func (x alertHistory) Prune(ctx context.Context, before time.Time, limit int) (int, error) {
	if limit <= 0 {
		return 0, store.ErrInvalid
	}
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM alert_events WHERE id IN (
			SELECT e.id FROM alert_events e WHERE e.created_at < $1
			AND NOT EXISTS (SELECT 1 FROM delivery_outbox o WHERE o.event_id = e.id
				AND o.state IN ('pending', 'in_flight', 'failed_retryable'))
			ORDER BY e.created_at, e.id LIMIT $2)`, before.UTC(), limit)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return nil
	})
	return int(n), err
}

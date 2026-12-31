package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type audit struct{ s *Store }

// Audit returns the append-only audit log.
func (s *Store) Audit() store.Audit { return audit{s} }

const auditColumns = `id, at, actor_kind, actor_id, action, target_kind, target_id, outcome, request_id, ip_prefix, details`

// insertAudit writes the events waiting in a write's context, in its
// transaction.
func (s *Store) insertAudit(ctx context.Context, tx pgx.Tx, p store.PendingAudit) error {
	events, err := p.Records(s.now())
	if err != nil {
		return err
	}
	for _, e := range events {
		if err := insertAuditRow(ctx, tx, e); err != nil {
			return err
		}
	}
	return nil
}

func insertAuditRow(ctx context.Context, tx pgx.Tx, e store.AuditEvent) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_events (`+auditColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb)`,
		e.ID, e.At, e.ActorKind, orNull(e.ActorID), e.Action, orNull(e.TargetKind), orNull(e.TargetID),
		e.Outcome, orNull(e.RequestID), orNull(e.IPPrefix), string(e.Details))
	return err
}

func (x audit) Append(ctx context.Context, e store.AuditEvent) (store.AuditEvent, error) {
	e = store.NewAuditRecord(e, x.s.now())
	if err := store.ValidateAuditEvent(e); err != nil {
		return store.AuditEvent{}, err
	}
	if err := x.s.write(ctx, func(tx pgx.Tx) error { return insertAuditRow(ctx, tx, e) }); err != nil {
		return store.AuditEvent{}, err
	}
	return e, nil
}

func (x audit) List(ctx context.Context, q store.AuditQuery) ([]store.AuditEvent, error) {
	q, err := store.NormalizeAuditQuery(q)
	if err != nil {
		return nil, err
	}
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if q.ActorID != "" {
		add("actor_id = $%d", q.ActorID)
	}
	if q.Action != "" {
		add("action = $%d", q.Action)
	}
	if q.TargetKind != "" {
		add("target_kind = $%d", q.TargetKind)
	}
	if q.TargetID != "" {
		add("target_id = $%d", q.TargetID)
	}
	if q.From != nil {
		add("at >= $%d", utc(*q.From))
	}
	if q.To != nil {
		add("at < $%d", utc(*q.To))
	}
	if q.Before != nil {
		args = append(args, utc(q.Before.At), q.Before.ID)
		where = append(where, fmt.Sprintf("(at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	query := `SELECT ` + auditColumns + ` FROM audit_events`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	args = append(args, q.Limit)
	query += fmt.Sprintf(` ORDER BY at DESC, id DESC LIMIT $%d`, len(args))
	rows, err := x.s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []store.AuditEvent{}
	for rows.Next() {
		var e store.AuditEvent
		var details string
		var actor, tkind, tid, req, ip *string
		if err := rows.Scan(&e.ID, &e.At, &e.ActorKind, &actor, &e.Action, &tkind, &tid, &e.Outcome, &req, &ip, &details); err != nil {
			return nil, mapErr(err)
		}
		e.At = utc(e.At)
		e.ActorID, e.TargetKind, e.TargetID, e.RequestID, e.IPPrefix = deref(actor), deref(tkind), deref(tid), deref(req), deref(ip)
		e.Details = []byte(details)
		out = append(out, e)
	}
	return out, mapErr(rows.Err())
}

func (x audit) PruneOlderThan(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if err := store.ValidateAuditPrune(limit); err != nil {
		return 0, err
	}
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM audit_events WHERE id IN (
			SELECT id FROM audit_events WHERE at < $1 ORDER BY at, id LIMIT $2)`, utc(cutoff), limit)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

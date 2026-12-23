package sqlite

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type audit struct{ s *Store }

// Audit returns the append-only audit log.
func (s *Store) Audit() store.Audit { return audit{s} }

const auditColumns = `id, at, actor_kind, actor_id, action, target_kind, target_id, outcome, request_id, ip_prefix, details`

// insertAudit writes the events waiting in a write's context, in its
// transaction.
func (s *Store) insertAudit(ctx context.Context, tx *sql.Tx, p store.PendingAudit) error {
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

func insertAuditRow(ctx context.Context, tx *sql.Tx, e store.AuditEvent) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_events (`+auditColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, fmtTime(e.At), e.ActorKind, orNull(e.ActorID), e.Action, orNull(e.TargetKind), orNull(e.TargetID),
		e.Outcome, orNull(e.RequestID), orNull(e.IPPrefix), string(e.Details))
	return err
}

func (x audit) Append(ctx context.Context, e store.AuditEvent) (store.AuditEvent, error) {
	e = store.NewAuditRecord(e, x.s.now())
	if err := store.ValidateAuditEvent(e); err != nil {
		return store.AuditEvent{}, err
	}
	if err := x.s.write(ctx, func(tx *sql.Tx) error { return insertAuditRow(ctx, tx, e) }); err != nil {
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
		where = append(where, cond)
		args = append(args, v)
	}
	if q.ActorID != "" {
		add("actor_id = ?", q.ActorID)
	}
	if q.Action != "" {
		add("action = ?", q.Action)
	}
	if q.TargetKind != "" {
		add("target_kind = ?", q.TargetKind)
	}
	if q.TargetID != "" {
		add("target_id = ?", q.TargetID)
	}
	if q.From != nil {
		add("at >= ?", fmtTime(*q.From))
	}
	if q.To != nil {
		add("at < ?", fmtTime(*q.To))
	}
	if q.Before != nil {
		at := fmtTime(q.Before.At)
		where = append(where, "(at < ? OR (at = ? AND id < ?))")
		args = append(args, at, at, q.Before.ID)
	}
	query := `SELECT ` + auditColumns + ` FROM audit_events`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY at DESC, id DESC LIMIT ?`
	args = append(args, q.Limit)
	rows, err := x.s.r.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.AuditEvent{}
	for rows.Next() {
		var e store.AuditEvent
		var at, details string
		var actor, tkind, tid, req, ip sql.NullString
		if err := rows.Scan(&e.ID, &at, &e.ActorKind, &actor, &e.Action, &tkind, &tid, &e.Outcome, &req, &ip, &details); err != nil {
			return nil, mapErr(err)
		}
		if e.At, err = parseTime(at); err != nil {
			return nil, mapErr(err)
		}
		e.ActorID, e.TargetKind, e.TargetID, e.RequestID, e.IPPrefix = actor.String, tkind.String, tid.String, req.String, ip.String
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
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM audit_events WHERE id IN (
			SELECT id FROM audit_events WHERE at < ? ORDER BY at, id LIMIT ?)`, fmtTime(cutoff), limit)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

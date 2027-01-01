package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type summaries struct {
	s *Store
	f store.SummaryFamily
}

// Summaries returns the summary store.
func (s *Store) Summaries() store.Summaries { return summaries{s, store.FamilySummary} }

// GeoSummaries returns the geography breakdown's summary store, which
// has the same layout in its own tables.
func (s *Store) GeoSummaries() store.Summaries { return summaries{s, store.FamilyGeo} }

// ownTx returns tx when it is one of this engine's transactions.
func ownTx(tx store.Tx) (store.Tx, error) {
	if tx == nil || tx.Engine() != engine {
		return nil, fmt.Errorf("%w: a transaction of another engine", store.ErrInvalid)
	}
	return tx, nil
}

func (x summaries) MergeTx(ctx context.Context, tx store.Tx, level store.SummaryLevel, agentID string, start time.Time, merge store.MergeFunc) error {
	if err := store.ValidateSummaryKey(level, agentID, start); err != nil {
		return err
	}
	tx, err := ownTx(tx)
	if err != nil {
		return err
	}
	table := x.f.Table(level)
	ms := start.UnixMilli()
	var old []byte
	err = tx.QueryRow(ctx, `SELECT payload FROM `+table+` WHERE agent_id = $1 AND start_ms = $2 FOR UPDATE`, agentID, ms).Scan(&old)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	payload, requests, err := merge(old)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO `+table+` (agent_id, start_ms, requests, payload, updated_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (agent_id, start_ms) DO UPDATE SET requests = excluded.requests, payload = excluded.payload,
			updated_at = excluded.updated_at`, agentID, ms, requests, payload, utc(x.s.now()))
	return err
}

func (x summaries) CoverTx(ctx context.Context, tx store.Tx, agentID string, at time.Time, join time.Duration) error {
	if agentID == "" {
		return fmt.Errorf("%w: agent ID is required", store.ErrInvalid)
	}
	tx, err := ownTx(tx)
	if err != nil {
		return err
	}
	return cover(ctx, tx, x.f, agentID, at.UnixMilli(), join.Milliseconds())
}

// cover grows the agent's latest span to atMs, or starts a new one.
func cover(ctx context.Context, tx store.Tx, f store.SummaryFamily, agentID string, atMs, joinMs int64) error {
	var from, to int64
	err := tx.QueryRow(ctx, `SELECT from_ms, to_ms FROM `+f.CoverageTable()+` WHERE agent_id = $1
		ORDER BY from_ms DESC LIMIT 1 FOR UPDATE`, agentID).Scan(&from, &to)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case atMs >= from && atMs <= to:
		return nil
	case atMs > to && atMs-to <= joinMs:
		_, err = tx.Exec(ctx, `UPDATE `+f.CoverageTable()+` SET to_ms = $1 WHERE agent_id = $2 AND from_ms = $3`, atMs, agentID, from)
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO `+f.CoverageTable()+` (agent_id, from_ms, to_ms) VALUES ($1, $2, $3)
		ON CONFLICT (agent_id, from_ms) DO NOTHING`, agentID, atMs, atMs)
	return err
}

func (x summaries) Cover(ctx context.Context, agentID string, at time.Time, join time.Duration) error {
	if agentID == "" {
		return fmt.Errorf("%w: agent ID is required", store.ErrInvalid)
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return cover(ctx, pgTx{tx}, x.f, agentID, at.UnixMilli(), join.Milliseconds())
	})
}

func (x summaries) Range(ctx context.Context, level store.SummaryLevel, agentIDs []string, from, to time.Time) ([]store.SummaryRow, error) {
	if !level.Valid() {
		return nil, fmt.Errorf("%w: summary level %q is not known", store.ErrInvalid, level)
	}
	table := x.f.Table(level)
	var out []store.SummaryRow
	for _, id := range agentIDs {
		rows, err := x.s.pool.Query(ctx, `SELECT start_ms, requests, payload FROM `+table+`
			WHERE agent_id = $1 AND start_ms >= $2 AND start_ms < $3 ORDER BY start_ms`, id, from.UnixMilli(), to.UnixMilli())
		if err != nil {
			return nil, mapErr(err)
		}
		for rows.Next() {
			r := store.SummaryRow{AgentID: id, Level: level}
			var ms int64
			if err := rows.Scan(&ms, &r.Requests, &r.Payload); err != nil {
				rows.Close()
				return nil, mapErr(err)
			}
			r.Start = time.UnixMilli(ms).UTC()
			out = append(out, r)
		}
		rows.Close()
		err = rows.Err()
		if err != nil {
			return nil, mapErr(err)
		}
	}
	return out, nil
}

func (x summaries) Coverage(ctx context.Context, agentIDs []string, from, to time.Time) ([]store.CoverageSpan, error) {
	var out []store.CoverageSpan
	for _, id := range agentIDs {
		rows, err := x.s.pool.Query(ctx, `SELECT from_ms, to_ms FROM `+x.f.CoverageTable()+`
			WHERE agent_id = $1 AND to_ms >= $2 AND from_ms < $3 ORDER BY from_ms`, id, from.UnixMilli(), to.UnixMilli())
		if err != nil {
			return nil, mapErr(err)
		}
		for rows.Next() {
			var f, t int64
			if err := rows.Scan(&f, &t); err != nil {
				rows.Close()
				return nil, mapErr(err)
			}
			out = append(out, store.CoverageSpan{AgentID: id, From: time.UnixMilli(f).UTC(), To: time.UnixMilli(t).UTC()})
		}
		rows.Close()
		err = rows.Err()
		if err != nil {
			return nil, mapErr(err)
		}
	}
	return out, nil
}

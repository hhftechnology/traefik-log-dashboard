package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type archive struct{ s *Store }

// Archive returns the raw archive store.
func (s *Store) Archive() store.Archive { return archive{s} }

func placeholder(n int) string { return fmt.Sprintf("$%d", n) }

func (x archive) InsertTx(ctx context.Context, tx store.Tx, recs []store.ArchiveRecord) error {
	tx, err := ownTx(tx)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if err := store.ValidateArchiveRecord(r); err != nil {
			return err
		}
	}
	for start := 0; start < len(recs); start += store.ArchiveInsertChunk {
		chunk := recs[start:min(start+store.ArchiveInsertChunk, len(recs))]
		values := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*14)
		for i, r := range chunk {
			ph := make([]string, 14)
			for j := range ph {
				ph[j] = placeholder(i*14 + j + 1)
			}
			values[i] = "(" + strings.Join(ph, ", ") + ")"
			args = append(args, store.ArchiveArgs(r)...)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO archive_records (`+store.ArchiveColumns+`) VALUES `+
			strings.Join(values, ", "), args...); err != nil {
			return err
		}
	}
	agents, records, bytes := store.ArchiveTotals(recs)
	for _, a := range agents {
		if _, err := tx.Exec(ctx, `INSERT INTO archive_usage (agent_id, records, bytes) VALUES ($1, $2, $3)
			ON CONFLICT (agent_id) DO UPDATE SET records = archive_usage.records + excluded.records,
				bytes = archive_usage.bytes + excluded.bytes`, a, records[a], bytes[a]); err != nil {
			return err
		}
	}
	return nil
}

func (x archive) Search(ctx context.Context, q store.ArchiveQuery) ([]store.ArchiveRecord, error) {
	if err := store.ValidateArchiveQuery(q); err != nil {
		return nil, err
	}
	where, args := store.ArchiveFilters(q, placeholder, 4)
	args = append([]any{q.AgentID, q.From.UnixMilli(), q.To.UnixMilli()}, args...)
	args = append(args, q.Limit)
	rows, err := x.s.pool.Query(ctx, `SELECT id, `+store.ArchiveColumns+` FROM archive_records
		WHERE agent_id = $1 AND time_ms >= $2 AND time_ms < $3`+where+`
		ORDER BY time_ms DESC, id DESC LIMIT `+placeholder(len(args)), args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.ArchiveRecord
	for rows.Next() {
		r, err := store.ScanArchiveRecord(rows.Scan)
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, r)
	}
	return out, mapErr(rows.Err())
}

func (x archive) Count(ctx context.Context, q store.ArchiveQuery, upTo int) (int, error) {
	q.Limit = max(upTo, 1)
	if err := store.ValidateArchiveQuery(q); err != nil {
		return 0, err
	}
	where, args := store.ArchiveFilters(q, placeholder, 4)
	args = append([]any{q.AgentID, q.From.UnixMilli(), q.To.UnixMilli()}, args...)
	args = append(args, q.Limit)
	var n int
	err := x.s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM archive_records
		WHERE agent_id = $1 AND time_ms >= $2 AND time_ms < $3`+where+` LIMIT `+placeholder(len(args))+`) t`, args...).Scan(&n)
	return n, mapErr(err)
}

func (x archive) Usage(ctx context.Context) (store.ArchiveUsage, error) {
	var u store.ArchiveUsage
	var oldest, newest *int64
	err := x.s.pool.QueryRow(ctx, `SELECT COALESCE(SUM(records), 0)::BIGINT, COALESCE(SUM(bytes), 0)::BIGINT,
		(SELECT MIN(time_ms) FROM archive_records), (SELECT MAX(time_ms) FROM archive_records)
		FROM archive_usage`).Scan(&u.Records, &u.Bytes, &oldest, &newest)
	if err != nil {
		return store.ArchiveUsage{}, mapErr(err)
	}
	if oldest != nil && newest != nil {
		u.Oldest, u.Newest = time.UnixMilli(*oldest).UTC(), time.UnixMilli(*newest).UTC()
	}
	return u, nil
}

func (x archive) Range(ctx context.Context, agentID string) (time.Time, time.Time, bool, error) {
	var oldest, newest *int64
	err := x.s.pool.QueryRow(ctx, `SELECT MIN(time_ms), MAX(time_ms) FROM archive_records WHERE agent_id = $1`,
		agentID).Scan(&oldest, &newest)
	if err != nil {
		return time.Time{}, time.Time{}, false, mapErr(err)
	}
	if oldest == nil || newest == nil {
		return time.Time{}, time.Time{}, false, nil
	}
	return time.UnixMilli(*oldest).UTC(), time.UnixMilli(*newest).UTC(), true, nil
}

func (x archive) DeleteBatch(ctx context.Context, sel store.ArchiveDelete, limit int) (int, int64, error) {
	if err := store.ValidateArchiveDelete(limit); err != nil {
		return 0, 0, err
	}
	beforeMs, throughID := store.ArchiveDeleteBounds(sel)
	var n int
	var total int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		n, total = 0, 0
		rows, err := tx.Query(ctx, `DELETE FROM archive_records WHERE id IN (
			SELECT id FROM archive_records WHERE time_ms < $1 AND id <= $2 ORDER BY time_ms, id LIMIT $3)
			RETURNING agent_id, bytes`, beforeMs, throughID, limit)
		if err != nil {
			return err
		}
		var deleted []store.ArchiveRecord
		for rows.Next() {
			var r store.ArchiveRecord
			if err := rows.Scan(&r.AgentID, &r.Bytes); err != nil {
				rows.Close()
				return err
			}
			deleted = append(deleted, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		agents, records, bytes := store.ArchiveTotals(deleted)
		for _, a := range agents {
			if _, err := tx.Exec(ctx, `UPDATE archive_usage SET records = records - $1, bytes = bytes - $2
				WHERE agent_id = $3`, records[a], bytes[a], a); err != nil {
				return err
			}
			total += bytes[a]
		}
		n = len(deleted)
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return n, total, nil
}

func (x archive) MaxID(ctx context.Context) (int64, error) {
	var id *int64
	if err := x.s.pool.QueryRow(ctx, `SELECT MAX(id) FROM archive_records`).Scan(&id); err != nil {
		return 0, mapErr(err)
	}
	if id == nil {
		return 0, nil
	}
	return *id, nil
}

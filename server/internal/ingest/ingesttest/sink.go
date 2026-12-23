package ingesttest

import (
	"context"
	"fmt"
	"slices"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// CountingSink writes one row per batch to its own table, ingest_test_counts:
// the agent, the lowest and highest record number and how many records the
// batch held. It creates the table in the first batch's transaction.
type CountingSink struct{}

// Name is "counting".
func (CountingSink) Name() string { return "counting" }

// Apply records the batch.
func (CountingSink) Apply(ctx context.Context, tx store.Tx, b *ingest.Batch) error {
	if len(b.Records) == 0 {
		return nil
	}
	lo, hi := int(^uint(0)>>1), 0
	for _, r := range b.Records {
		n, err := RecordNumber(r.Record)
		if err != nil {
			return err
		}
		lo, hi = min(lo, n), max(hi, n)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS ingest_test_counts (
		agent_id TEXT NOT NULL, lo INTEGER NOT NULL, hi INTEGER NOT NULL, n INTEGER NOT NULL)`); err != nil {
		return err
	}
	q := `INSERT INTO ingest_test_counts (agent_id, lo, hi, n) VALUES (?, ?, ?, ?)`
	if tx.Engine() == "postgres" {
		q = `INSERT INTO ingest_test_counts (agent_id, lo, hi, n) VALUES ($1, $2, $3, $4)`
	}
	_, err := tx.Exec(ctx, q, b.AgentID, lo, hi, len(b.Records))
	return err
}

// Span is one batch the counting sink recorded.
type Span struct{ Lo, Hi, N int }

// Check reads what the counting sink recorded for agentID through a
// write transaction (which commits nothing) and checks that records
// 1..want were each applied exactly once: every batch holds consecutive
// numbers, batches do not overlap and together cover 1..want.
func Check(ctx context.Context, s store.Ingest, agentID string, want int) (total int, err error) {
	var spans []Span
	err = s.Commit(ctx, store.IngestBatch{AgentID: agentID}, func(ctx context.Context, tx store.Tx) error {
		q := `SELECT COUNT(*), COALESCE(SUM(n), 0) FROM ingest_test_counts WHERE agent_id = ?`
		if tx.Engine() == "postgres" {
			q = `SELECT COUNT(*), COALESCE(SUM(n), 0) FROM ingest_test_counts WHERE agent_id = $1`
		}
		var rows int
		if err := tx.QueryRow(ctx, q, agentID).Scan(&rows, &total); err != nil {
			return err
		}
		for i := range rows {
			q := `SELECT lo, hi, n FROM ingest_test_counts WHERE agent_id = ? ORDER BY lo LIMIT 1 OFFSET ?`
			if tx.Engine() == "postgres" {
				q = `SELECT lo, hi, n FROM ingest_test_counts WHERE agent_id = $1 ORDER BY lo LIMIT 1 OFFSET $2`
			}
			var sp Span
			if err := tx.QueryRow(ctx, q, agentID, i).Scan(&sp.Lo, &sp.Hi, &sp.N); err != nil {
				return err
			}
			spans = append(spans, sp)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	slices.SortFunc(spans, func(a, b Span) int { return a.Lo - b.Lo })
	next := 1
	for _, sp := range spans {
		if sp.Hi-sp.Lo+1 != sp.N || sp.Lo != next {
			return total, fmt.Errorf("batch %+v breaks the sequence at %d: a record was skipped or applied twice", sp, next)
		}
		next = sp.Hi + 1
	}
	if total != want || next != want+1 {
		return total, fmt.Errorf("sink total %d, want %d", total, want)
	}
	return total, nil
}

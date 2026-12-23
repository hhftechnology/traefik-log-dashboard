// Package ingest keeps every agent's records flowing into the dashboard's
// store, with or without a browser open. One pipeline per agent reads the
// agent's hub as a durable subscriber, groups records into batches and
// commits each batch in one store transaction: the sinks' rows first, then
// the progress of every source the batch touched and the agent cursor to
// resume from. Progress only moves forward and a record at or below the
// stored position of its source is skipped, so a crash or restart at any
// point replays records without counting them twice, and gaps the stream
// reports are stored instead of being skipped silently.
package ingest

import (
	"context"
	"encoding/json"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// Record is one ingested log record.
type Record struct {
	Source stream.Source
	Offset int64
	// Record is the parsed access-log record as the agent sent it.
	Record json.RawMessage
}

// Batch is what one transaction applies: new records in stream order and
// the gaps reported with them. A record appears in exactly one committed
// batch.
type Batch struct {
	AgentID string
	Records []Record
	Gaps    []store.IngestGap
}

// Sink writes what a batch means to it, such as summaries, inside the
// batch's transaction. Apply must use only tx for its writes; when it
// returns an error the batch, progress included, is rolled back and
// retried later. Apply may run more than once for one batch when the
// transaction is retried, each time in a new transaction.
type Sink interface {
	Name() string
	Apply(ctx context.Context, tx store.Tx, b *Batch) error
}

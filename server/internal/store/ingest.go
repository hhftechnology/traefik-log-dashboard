package store

import (
	"context"
	"time"
)

// Tx is the write transaction an ingest batch runs in. Sinks write their
// rows through it, so their data and the batch's progress commit together
// or not at all. Statements use the engine's placeholders: ? on SQLite,
// $1, $2 … on PostgreSQL; Engine says which.
type Tx interface {
	// Engine names the engine, such as "sqlite".
	Engine() string
	// Exec runs a statement and returns the number of rows it changed.
	Exec(ctx context.Context, query string, args ...any) (int64, error)
	// QueryRow runs a query that returns at most one row.
	QueryRow(ctx context.Context, query string, args ...any) Row
}

// Row is one result row of Tx.QueryRow. Its errors are the driver's.
type Row interface {
	Scan(dest ...any) error
}

// IngestProgress is how far one source of one agent has been ingested.
// A source's position is its generation and the byte offset the agent
// reported for its last ingested record; it only ever moves forward.
type IngestProgress struct {
	AgentID    string
	Source     string // the agent's source ID
	Generation int64
	Offset     int64
	// Seq counts the records ingested from this source, every generation
	// included.
	Seq       int64
	UpdatedAt time.Time
}

// Gap reasons ingestion stores. They are the stream's own.
const (
	GapRotated        = "rotated"
	GapTruncated      = "truncated"
	GapSourceMissing  = "source_missing"
	GapBufferOverflow = "buffer_overflow"
	GapCursorExpired  = "cursor_expired"
)

// IngestGap is a range of an agent's records that ingestion never saw.
// FromCursor is the agent cursor ingestion had reached before the gap and
// ToCursor the first one after it; either is empty when unknown. FirstAt
// and LastAt bound the records' times when the agent reported them, and
// are the time the gap was noticed otherwise.
type IngestGap struct {
	ID         int64
	AgentID    string
	Source     string // "" when the gap is not tied to one source
	FromCursor string
	ToCursor   string
	Reason     string
	FirstAt    time.Time
	LastAt     time.Time
}

// IngestState is what ingestion stored for one agent: the agent cursor to
// resume from ("" for none) and each source's progress, by source.
type IngestState struct {
	Cursor   string
	Progress []IngestProgress
}

// IngestBatch is the progress one batch commits. The store sets AgentID
// and UpdatedAt on every progress row and AgentID on every gap.
type IngestBatch struct {
	AgentID string
	// Cursor is the agent cursor after the batch; "" keeps the stored one.
	Cursor string
	// Restart forgets the agent's stored progress before Progress is
	// stored: its sources are read anew, at offsets that may be lower.
	Restart bool
	// After is the cursor a Restart batch was built on.
	After    string
	Progress []IngestProgress
	Gaps     []IngestGap
}

// Ingest stores ingestion progress and gaps per agent.
type Ingest interface {
	// State returns the stored cursor and progress. An agent that was
	// never ingested has an empty state, not ErrNotFound.
	State(ctx context.Context, agentID string) (IngestState, error)
	// Commit opens one write transaction, runs apply in it, then stores
	// the batch's progress, cursor and gaps: everything commits or
	// nothing does. A progress row that is not ahead of the stored one
	// (an older generation, or the same generation at the same or an
	// earlier offset) is ErrConflict and nothing commits, so a replayed
	// batch is never applied twice. A batch with Restart is compared with
	// the stored cursor instead: when that is no longer After, another
	// writer got there first and the batch is ErrConflict.
	Commit(ctx context.Context, b IngestBatch, apply func(ctx context.Context, tx Tx) error) error
	// Gaps returns the agent's recorded gaps, oldest first.
	Gaps(ctx context.Context, agentID string) ([]IngestGap, error)
}

// ValidateIngestBatch checks a batch before any engine writes it.
func ValidateIngestBatch(b IngestBatch) error {
	if b.AgentID == "" {
		return invalid("agent ID is required")
	}
	seen := map[string]bool{}
	for _, p := range b.Progress {
		switch {
		case p.Source == "":
			return invalid("progress source is required")
		case seen[p.Source]:
			return invalid("progress names source %s twice", p.Source)
		case p.Generation < 1 || p.Offset < 0 || p.Seq < 0:
			return invalid("progress of source %s is out of range", p.Source)
		}
		seen[p.Source] = true
	}
	for _, g := range b.Gaps {
		switch g.Reason {
		case GapRotated, GapTruncated, GapSourceMissing, GapBufferOverflow, GapCursorExpired:
		default:
			return invalid("gap reason %q is not known", g.Reason)
		}
		if g.FirstAt.IsZero() || g.LastAt.Before(g.FirstAt) {
			return invalid("gap times are out of order")
		}
	}
	return nil
}

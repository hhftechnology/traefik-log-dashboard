package store

import (
	"context"
	"time"
)

// SummaryLevel is the width of a stored summary row.
type SummaryLevel string

// The stored levels. Each has its own table: summary_minute,
// summary_hour and summary_day.
const (
	LevelMinute SummaryLevel = "minute"
	LevelHour   SummaryLevel = "hour"
	LevelDay    SummaryLevel = "day"
)

// Levels lists the levels, narrowest first.
var Levels = []SummaryLevel{LevelMinute, LevelHour, LevelDay}

// Width is the time one row of the level covers. Days are UTC days.
func (l SummaryLevel) Width() time.Duration {
	switch l {
	case LevelMinute:
		return time.Minute
	case LevelHour:
		return time.Hour
	case LevelDay:
		return 24 * time.Hour
	}
	return 0
}

// Valid reports whether l is one of Levels.
func (l SummaryLevel) Valid() bool { return l.Width() > 0 }

// SummaryRow is one agent's summary over one bucket. Payload is the
// analytics package's encoded summary; the store does not read it.
type SummaryRow struct {
	AgentID  string
	Level    SummaryLevel
	Start    time.Time // UTC, a multiple of the level's width
	Requests int64     // a copy of the payload's request count
	Payload  []byte
}

// CoverageSpan is a stretch of time during which an agent's ingestion was
// running. A bucket no span touches had no input: it is missing, never
// zero.
type CoverageSpan struct {
	AgentID  string
	From, To time.Time
}

// MergeFunc turns a row's stored payload (nil when there is no row) into
// the new payload and its request count.
type MergeFunc func(old []byte) (payload []byte, requests int64, err error)

// Summaries stores per-agent summaries and the coverage of ingestion.
type Summaries interface {
	// MergeTx reads the agent's row of level at start inside tx, locking
	// it where the engine has row locks, passes its payload to merge and
	// stores the result, all in tx. start must be a multiple of the
	// level's width.
	MergeTx(ctx context.Context, tx Tx, level SummaryLevel, agentID string, start time.Time, merge MergeFunc) error
	// CoverTx records that the agent's ingestion ran at at, in tx: the
	// latest span grows to at when it ended no more than join before at,
	// and a new span starts at at otherwise.
	CoverTx(ctx context.Context, tx Tx, agentID string, at time.Time, join time.Duration) error
	// Cover is CoverTx in a transaction of its own.
	Cover(ctx context.Context, agentID string, at time.Time, join time.Duration) error
	// Range returns the rows of level for the agents whose start is in
	// [from, to), by agent and start.
	Range(ctx context.Context, level SummaryLevel, agentIDs []string, from, to time.Time) ([]SummaryRow, error)
	// Coverage returns the agents' spans that overlap [from, to), by agent
	// and start.
	Coverage(ctx context.Context, agentIDs []string, from, to time.Time) ([]CoverageSpan, error)
}

// ValidateSummaryKey checks a row's level and start before an engine
// writes it.
func ValidateSummaryKey(level SummaryLevel, agentID string, start time.Time) error {
	switch {
	case !level.Valid():
		return invalid("summary level %q is not known", level)
	case agentID == "":
		return invalid("agent ID is required")
	case start.UnixMilli()%level.Width().Milliseconds() != 0:
		return invalid("summary start is not a multiple of the %s width", level)
	}
	return nil
}

// SummaryTable is the table of a level. Engines take table names only
// from here, never from input.
func SummaryTable(level SummaryLevel) string {
	return "summary_" + string(level)
}

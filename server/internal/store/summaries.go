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

	// NextPruneAgent returns the first agent ID after after, in byte
	// order, that has rows in target; ok is false when there is none. ""
	// starts at the first agent.
	NextPruneAgent(ctx context.Context, target PruneTarget, after string) (agentID string, ok bool, err error)
	// PruneBatch deletes, in one short transaction of its own, up to limit
	// of the agent's rows in target that start (for coverage: end) before
	// before, oldest first, and adds how many went to target's state, with
	// the agent as the point a stopped cycle resumes from. A minute or
	// hour row goes only while the row of the next wider level that holds
	// it exists, so pruning never drops a count no wider row has.
	PruneBatch(ctx context.Context, target PruneTarget, agentID string, before time.Time, limit int) (deleted int, err error)
	// FinishPrune records that a cycle over target ended at at.
	FinishPrune(ctx context.Context, target PruneTarget, at time.Time) error
	// PruneState returns target's state; the zero value when it was never
	// pruned.
	PruneState(ctx context.Context, target PruneTarget) (PruneState, error)
	// Oldest returns the earliest start of the agent's rows of level; ok
	// is false when the agent has none.
	Oldest(ctx context.Context, level SummaryLevel, agentID string) (start time.Time, ok bool, err error)
}

// PruneTarget is a table retention prunes: a summary level, or the
// coverage spans.
type PruneTarget string

// PruneCoverage is the coverage spans' target.
const PruneCoverage PruneTarget = "coverage"

// PruneTargets lists the targets in the order a cycle prunes them:
// narrower levels before the wider ones their rows are checked against.
var PruneTargets = []PruneTarget{PruneTarget(LevelMinute), PruneTarget(LevelHour), PruneTarget(LevelDay), PruneCoverage}

// Valid reports whether t is one of PruneTargets.
func (t PruneTarget) Valid() bool { return t == PruneCoverage || SummaryLevel(t).Valid() }

// PruneState is how far retention got with a target.
type PruneState struct {
	// Agent is the agent a cycle was pruning when it stopped; "" when no
	// cycle is in progress.
	Agent string
	// Deleted counts every row pruned from the target so far.
	Deleted int64
	// Finished is when the last whole cycle ended; zero when none has.
	Finished time.Time
}

// PruneTable returns target's table of the default family and the key
// column its batches order by.
func PruneTable(target PruneTarget) (table, key string) {
	return FamilySummary.PruneTable(target)
}

// SummaryFamily names a set of summary tables that share one layout: rows
// per level, coverage spans and prune state. Engines take table names
// only from a family, never from input.
type SummaryFamily string

// The families. FamilySummary holds the request summaries (migration
// 0007); FamilyGeo holds the geography breakdown (migration 0019), kept
// apart so the other queries never read it.
const (
	FamilySummary SummaryFamily = "summary"
	FamilyGeo     SummaryFamily = "geo_summary"
)

// Valid reports whether f is one of the families.
func (f SummaryFamily) Valid() bool { return f == FamilySummary || f == FamilyGeo }

// Table is the family's table of a level, such as summary_minute.
func (f SummaryFamily) Table(level SummaryLevel) string { return string(f) + "_" + string(level) }

// CoverageTable is the family's coverage spans table.
func (f SummaryFamily) CoverageTable() string { return string(f) + "_coverage" }

// PruneStateTable is the family's retention state table.
func (f SummaryFamily) PruneStateTable() string { return string(f) + "_prune" }

// PruneTable returns target's table in the family and the key column its
// batches order by.
func (f SummaryFamily) PruneTable(target PruneTarget) (table, key string) {
	if target == PruneCoverage {
		return f.CoverageTable(), "from_ms"
	}
	return f.Table(SummaryLevel(target)), "start_ms"
}

// Wider returns the next wider level and true, or false for the widest.
func (l SummaryLevel) Wider() (SummaryLevel, bool) {
	switch l {
	case LevelMinute:
		return LevelHour, true
	case LevelHour:
		return LevelDay, true
	}
	return "", false
}

// ValidatePrune checks a prune batch's arguments before an engine runs it.
func ValidatePrune(target PruneTarget, agentID string, limit int) error {
	switch {
	case !target.Valid():
		return invalid("prune target %q is not known", target)
	case agentID == "":
		return invalid("agent ID is required")
	case limit < 1:
		return invalid("prune batch limit must be positive")
	}
	return nil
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

// SummaryTable is the default family's table of a level.
func SummaryTable(level SummaryLevel) string {
	return FamilySummary.Table(level)
}

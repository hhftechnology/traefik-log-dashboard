package store

import (
	"context"
	"time"
)

// ArchiveRecord is one request in the opt-in raw archive. It holds only
// the fields the archive keeps, already redacted: never headers, the user
// agent or an unredacted query string. An empty string or a nil pointer
// means the record had no value, or the archive does not store it.
type ArchiveRecord struct {
	// ID is assigned by the store, in insert order, and never reused.
	ID       int64
	AgentID  string
	Time     time.Time // UTC, to the millisecond
	ClientIP string
	Method   string
	Host     string
	Path     string // without the query string
	Query    string // keys only, values redacted
	Service  string
	Router   string
	// EntryPoint is the Traefik entry point.
	EntryPoint string
	Status     *int64
	DurationMs *int64
	SizeBytes  *int64
	// Bytes is the record's size as the archive's budget counts it.
	Bytes int64
}

// ArchiveQuery selects one agent's records in [From, To), newest first.
// Empty filters match everything. With HasBefore set it continues a page:
// only records older than (BeforeTime, BeforeID), in that order, match.
type ArchiveQuery struct {
	AgentID string
	From    time.Time
	To      time.Time
	// StatusMin and StatusMax bound the status, inclusive; 0 means no bound.
	StatusMin, StatusMax int64
	Method               string
	Host                 string
	Service              string
	Router               string
	ClientIP             string
	PathPrefix           string
	HasBefore            bool
	BeforeTime           time.Time
	BeforeID             int64
	Limit                int
}

// ArchiveUsage is what the archive holds over every agent.
type ArchiveUsage struct {
	Records int64
	Bytes   int64
	// Oldest and Newest are the times of the oldest and newest record;
	// zero when it holds none.
	Oldest, Newest time.Time
}

// ArchiveDelete selects the records a cleanup batch deletes: those older
// than Before (zero: any age) with an ID at most ThroughID (0: any ID).
type ArchiveDelete struct {
	Before    time.Time
	ThroughID int64
}

// Archive stores the opt-in raw archive and counts its records and bytes
// per agent, in the same transaction as every insert and delete, so the
// counts always match the rows.
type Archive interface {
	// InsertTx adds records inside an ingest batch's transaction.
	InsertTx(ctx context.Context, tx Tx, recs []ArchiveRecord) error
	// Search returns up to q.Limit records of q, newest first (by time,
	// then ID).
	Search(ctx context.Context, q ArchiveQuery) ([]ArchiveRecord, error)
	// Count returns how many records q matches, counting no further than
	// upTo (q.Limit is ignored).
	Count(ctx context.Context, q ArchiveQuery, upTo int) (int, error)
	// Usage returns what the archive holds over every agent.
	Usage(ctx context.Context) (ArchiveUsage, error)
	// Range returns the times of the agent's oldest and newest records;
	// ok is false when it has none.
	Range(ctx context.Context, agentID string) (oldest, newest time.Time, ok bool, err error)
	// DeleteBatch deletes, in one short transaction of its own, up to
	// limit of the oldest records (by time, then ID) sel selects, and
	// returns how many went and their bytes. A batch that is cut off
	// deletes nothing and is simply run again.
	DeleteBatch(ctx context.Context, sel ArchiveDelete, limit int) (deleted int, bytes int64, err error)
	// MaxID returns the highest record ID assigned so far; 0 when none.
	MaxID(ctx context.Context) (int64, error)
}

// ValidateArchiveQuery checks a search before an engine runs it.
func ValidateArchiveQuery(q ArchiveQuery) error {
	switch {
	case q.AgentID == "":
		return invalid("agent ID is required")
	case q.Limit < 1:
		return invalid("archive search limit must be positive")
	case !q.From.Before(q.To):
		return invalid("archive search interval is empty")
	}
	return nil
}

// ValidateArchiveDelete checks a cleanup batch's limit.
func ValidateArchiveDelete(limit int) error {
	if limit < 1 {
		return invalid("archive delete batch limit must be positive")
	}
	return nil
}

// ValidateArchiveRecord checks a record before an engine inserts it.
func ValidateArchiveRecord(r ArchiveRecord) error {
	switch {
	case r.AgentID == "":
		return invalid("agent ID is required")
	case r.Time.IsZero():
		return invalid("archive record time is required")
	case r.Bytes < 1:
		return invalid("archive record size must be positive")
	}
	return nil
}

// ArchiveDeleteBounds returns sel's bounds as numbers an engine compares
// with: the time bound in milliseconds and the ID bound, each the largest
// value when sel leaves it open.
func ArchiveDeleteBounds(sel ArchiveDelete) (beforeMs, throughID int64) {
	const maxInt64 = 1<<63 - 1
	beforeMs, throughID = maxInt64, maxInt64
	if !sel.Before.IsZero() {
		beforeMs = sel.Before.UnixMilli()
	}
	if sel.ThroughID > 0 {
		throughID = sel.ThroughID
	}
	return beforeMs, throughID
}

// ArchiveFilters returns the WHERE clause of q's filters after the agent
// and interval, with ph naming the n-th placeholder, and its arguments.
// Both engines search with it, so they filter the same way.
func ArchiveFilters(q ArchiveQuery, ph func(n int) string, next int) (string, []any) {
	var sql string
	var args []any
	add := func(clause string, vals ...any) {
		for range vals {
			clause = replaceFirst(clause, "?", ph(next))
			next++
		}
		sql += " AND " + clause
		args = append(args, vals...)
	}
	if q.HasBefore {
		ms := q.BeforeTime.UnixMilli()
		add("(time_ms < ? OR (time_ms = ? AND id < ?))", ms, ms, q.BeforeID)
	}
	if q.StatusMin > 0 {
		add("status >= ?", q.StatusMin)
	}
	if q.StatusMax > 0 {
		add("status <= ?", q.StatusMax)
	}
	for _, f := range []struct{ col, v string }{
		{"method", q.Method}, {"host", q.Host}, {"service", q.Service}, {"router", q.Router}, {"client_ip", q.ClientIP},
	} {
		if f.v != "" {
			add(f.col+" = ?", f.v)
		}
	}
	if q.PathPrefix != "" {
		// substr counts characters on both engines, as the rune count does.
		add("substr(path, 1, ?) = ?", int64(len([]rune(q.PathPrefix))), q.PathPrefix)
	}
	return sql, args
}

func replaceFirst(s, old, repl string) string {
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return s[:i] + repl + s[i+len(old):]
		}
	}
	return s
}

// ArchiveColumns are the stored columns, in the order engines insert and
// select them (id first when selecting).
const ArchiveColumns = "agent_id, time_ms, client_ip, method, host, path, query, status, duration_ms, size_bytes, service, router, entry_point, bytes"

// ArchiveArgs returns r's values in ArchiveColumns order, empty strings as
// NULL.
func ArchiveArgs(r ArchiveRecord) []any {
	s := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	n := func(p *int64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	return []any{r.AgentID, r.Time.UnixMilli(), s(r.ClientIP), s(r.Method), s(r.Host), s(r.Path), s(r.Query),
		n(r.Status), n(r.DurationMs), n(r.SizeBytes), s(r.Service), s(r.Router), s(r.EntryPoint), r.Bytes}
}

// ScanArchiveRecord reads one row of "id, " + ArchiveColumns.
func ScanArchiveRecord(scan func(dest ...any) error) (ArchiveRecord, error) {
	var r ArchiveRecord
	var ms int64
	var ip, method, host, path, query, service, router, entry *string
	err := scan(&r.ID, &r.AgentID, &ms, &ip, &method, &host, &path, &query,
		&r.Status, &r.DurationMs, &r.SizeBytes, &service, &router, &entry, &r.Bytes)
	if err != nil {
		return ArchiveRecord{}, err
	}
	r.Time = time.UnixMilli(ms).UTC()
	for _, f := range []struct {
		src *string
		dst *string
	}{{ip, &r.ClientIP}, {method, &r.Method}, {host, &r.Host}, {path, &r.Path}, {query, &r.Query},
		{service, &r.Service}, {router, &r.Router}, {entry, &r.EntryPoint}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	return r, nil
}

// ArchiveInsertChunk is the most records one INSERT statement carries.
const ArchiveInsertChunk = 200

// ArchiveTotals adds up records and bytes per agent, in first-seen order.
func ArchiveTotals(recs []ArchiveRecord) (agents []string, records, bytes map[string]int64) {
	records, bytes = map[string]int64{}, map[string]int64{}
	for _, r := range recs {
		if _, ok := records[r.AgentID]; !ok {
			agents = append(agents, r.AgentID)
		}
		records[r.AgentID]++
		bytes[r.AgentID] += r.Bytes
	}
	return agents, records, bytes
}

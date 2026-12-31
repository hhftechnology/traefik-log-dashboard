package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// The agent's v1 operations the CLI reads (T11.5). Each is the agent side
// of a contract operation: the pages are the contract's AccessLogPage and
// ErrorLogPage, the system report its AgentSystem, less the fields the
// dashboard fills (countryCode, agentId).
const (
	AccessLogsPath = "/api/v1/logs/access"
	ErrorLogsPath  = "/api/v1/logs/error"
	SystemPath     = "/api/v1/system"
)

// pageLimit is the most records the agent returns in one page.
const pageLimit = 1000

// extraPages bounds the pages read past the ones max records need: a page
// can come back short or empty when the agent's scan budget runs out.
const extraPages = 8

// contractTime is how the contract writes a time: RFC 3339, UTC, three
// fraction digits.
const contractTime = "2006-01-02T15:04:05.000Z"

// AccessRecordV1 is the contract's AccessLogRecord. A missing value is
// null, never 0 or "".
type AccessRecordV1 struct {
	ID          string  `json:"id"`
	Time        string  `json:"time"`
	ClientIP    *string `json:"clientIp"`
	Method      *string `json:"method"`
	Host        *string `json:"host"`
	Path        *string `json:"path"`
	Status      *int    `json:"status"`
	DurationMs  *int64  `json:"durationMs"`
	SizeBytes   *int64  `json:"sizeBytes"`
	Service     *string `json:"service"`
	Router      *string `json:"router"`
	EntryPoint  *string `json:"entryPoint"`
	CountryCode *string `json:"countryCode,omitempty"`
}

// ErrorRecordV1 is the contract's ErrorLogRecord.
type ErrorRecordV1 struct {
	Time    string  `json:"time"`
	Level   string  `json:"level"`
	Message string  `json:"message"`
	Source  *string `json:"source"`
}

// PageV1 is the contract's AccessLogPage or ErrorLogPage: records newest
// first, and a cursor to the next page or null at the end.
type PageV1[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// SystemV1 is the contract's AgentSystem as the agent serves it. Unknown
// values are null; with monitoring disabled every value is null.
type SystemV1 struct {
	// AgentID is set by the dashboard; the agent leaves it out.
	AgentID     *string `json:"agentId,omitempty"`
	Monitoring  string  `json:"monitoring"`
	CollectedAt *string `json:"collectedAt"`
	CPU         struct {
		UsagePercent *float64 `json:"usagePercent"`
		Cores        *int     `json:"cores"`
	} `json:"cpu"`
	Memory struct {
		TotalBytes *uint64 `json:"totalBytes"`
		UsedBytes  *uint64 `json:"usedBytes"`
	} `json:"memory"`
	Disks []struct {
		Path string `json:"path"`
		// MountPoint is the agent's addition; the contract has no field
		// for it yet.
		MountPoint *string `json:"mountPoint,omitempty"`
		TotalBytes *uint64 `json:"totalBytes"`
		UsedBytes  *uint64 `json:"usedBytes"`
	} `json:"disks"`
}

// Window limits records to [From, To). A zero From means no lower limit, a
// zero To means now.
type Window struct {
	From, To time.Time
}

// Contains reports whether t is in the window.
func (w Window) Contains(t time.Time) bool {
	return (w.From.IsZero() || !t.Before(w.From)) && (w.To.IsZero() || t.Before(w.To))
}

// query is the window as the agent's from and to parameters.
func (w Window) query() url.Values {
	q := url.Values{}
	from := w.From
	if from.IsZero() {
		from = time.Unix(0, 0)
	}
	q.Set("from", from.UTC().Format(contractTime))
	if !w.To.IsZero() {
		q.Set("to", w.To.UTC().Format(contractTime))
	}
	return q
}

// FromAccessRecord maps one contract record to the CLI's record. Times stay
// as the contract writes them, durations go from milliseconds to the
// nanoseconds the cards expect, and a null status or duration is marked
// missing rather than turned into 0.
func FromAccessRecord(r AccessRecordV1) TraefikLog {
	l := TraefikLog{
		ID:             r.ID,
		StartUTC:       r.Time,
		ClientHost:     deref(r.ClientIP),
		ClientAddr:     deref(r.ClientIP),
		RequestMethod:  deref(r.Method),
		RequestHost:    deref(r.Host),
		RequestPath:    deref(r.Path),
		ServiceName:    deref(r.Service),
		RouterName:     deref(r.Router),
		EntryPointName: deref(r.EntryPoint),
	}
	if r.Status != nil {
		l.DownstreamStatus = *r.Status
	} else {
		l.StatusMissing = true
	}
	if r.DurationMs != nil {
		l.Duration = *r.DurationMs * int64(time.Millisecond)
	} else {
		l.DurationMissing = true
	}
	if r.SizeBytes != nil {
		l.DownstreamContentSize = int(*r.SizeBytes)
	}
	return l
}

// FromErrorRecord maps one contract error record to the CLI's.
func FromErrorRecord(r ErrorRecordV1) ErrorRecord {
	return ErrorRecord{Time: r.Time, Level: r.Level, Message: r.Message, Source: deref(r.Source)}
}

// FromSystem maps the agent's system report to the CLI's system card data.
// It returns nil when monitoring is disabled or nothing is known, so the
// system row is left out instead of showing zeros.
func FromSystem(s SystemV1) *SystemStats {
	if s.Monitoring != "enabled" {
		return nil
	}
	var out SystemStats
	known := false
	if v := s.CPU.UsagePercent; v != nil {
		out.CPU.UsagePercent, known = *v, true
	}
	if v := s.CPU.Cores; v != nil {
		out.CPU.Cores, known = *v, true
	}
	if t, u := s.Memory.TotalBytes, s.Memory.UsedBytes; t != nil && u != nil && *t > 0 {
		free := *t - min(*u, *t)
		out.Memory = MemoryStats{Total: *t, Used: *u, Free: free, Available: free, UsedPercent: float64(*u) / float64(*t) * 100}
		known = true
	}
	// The card has room for one disk: the first one the agent could
	// measure, which is the log directory by default.
	for _, d := range s.Disks {
		if d.TotalBytes != nil && d.UsedBytes != nil && *d.TotalBytes > 0 {
			t, u := *d.TotalBytes, *d.UsedBytes
			out.Disk = DiskStats{Total: t, Used: u, Free: t - min(u, t), UsedPercent: float64(u) / float64(t) * 100}
			known = true
			break
		}
	}
	if !known {
		return nil
	}
	return &out
}

// FetchAccessLogs reads the newest max access records in w from the agent,
// following page cursors, and returns them oldest first. A record is
// counted once even if it comes back on two pages. The agent's v1 reads
// never move a shared position or checkpoint.
func FetchAccessLogs(ctx context.Context, agent Getter, max int, w Window) ([]TraefikLog, error) {
	seen := map[string]bool{}
	out := make([]TraefikLog, 0, min(max, pageLimit))
	err := readPages(ctx, agent, AccessLogsPath, max, w, func(items []AccessRecordV1) int {
		n := 0
		for _, it := range items {
			if len(out) == max {
				break
			}
			if it.ID != "" {
				if seen[it.ID] {
					continue
				}
				seen[it.ID] = true
			}
			out = append(out, FromAccessRecord(it))
			n++
		}
		return n
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}

// FetchErrorLogs reads the newest max error records in w, oldest first.
func FetchErrorLogs(ctx context.Context, agent Getter, max int, w Window) ([]ErrorRecord, error) {
	out := make([]ErrorRecord, 0, min(max, pageLimit))
	err := readPages(ctx, agent, ErrorLogsPath, max, w, func(items []ErrorRecordV1) int {
		n := 0
		for _, it := range items {
			if len(out) == max {
				break
			}
			out = append(out, FromErrorRecord(it))
			n++
		}
		return n
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}

// readPages asks path for pages until take has kept max records, the agent
// has no next page, or the page bound is reached.
func readPages[T any](ctx context.Context, agent Getter, path string, max int, w Window, take func([]T) int) error {
	q := w.query()
	kept := 0
	for page := 0; kept < max && page < max/pageLimit+extraPages; page++ {
		q.Set("limit", strconv.Itoa(min(pageLimit, max-kept)))
		body, err := agent.Get(ctx, path, q)
		if err != nil {
			return err
		}
		var p PageV1[T]
		if err := json.Unmarshal(body, &p); err != nil {
			return fmt.Errorf("agent %s answer: %w", path, err)
		}
		kept += take(p.Items)
		if p.NextCursor == nil || *p.NextCursor == "" {
			return nil
		}
		q.Set("cursor", *p.NextCursor)
	}
	return nil
}

// FetchSystemStats reads the agent's host resources. It returns nil, nil
// when the agent does not monitor them.
func FetchSystemStats(ctx context.Context, agent Getter) (*SystemStats, error) {
	body, err := agent.Get(ctx, SystemPath, nil)
	if err != nil {
		return nil, err
	}
	var s SystemV1
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, fmt.Errorf("agent %s answer: %w", SystemPath, err)
	}
	return FromSystem(s), nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

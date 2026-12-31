package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// The agent's v1 operations the dashboard forwards to (T11.5). Each is one
// GET to a fixed agent route with validated, bounded query values: nothing a
// caller sends to the dashboard reaches the agent except the parameters the
// operation names. Each call has a timeout and a bound on the answer's
// size.

// Agent routes of the v1 operations. These are the only paths the
// dashboard requests from an agent besides its streams and health.
const (
	OpSystem     = "/api/v1/system"
	OpAccessLogs = "/api/v1/logs/access"
	OpErrorLogs  = "/api/v1/logs/error"
	OpLogFiles   = "/api/v1/log-files"
	// OpLogFile is followed by "/" and the escaped file name.
	OpLogFile = "/api/v1/log-files"
)

// DefaultOpTimeout bounds one operation, from the request to the end of
// the answer's body.
const DefaultOpTimeout = 10 * time.Second

// Answer bounds.
const (
	maxPageBytes  = 16 << 20
	maxSmallBytes = 2 << 20
)

// More errors a call returns.
var (
	// ErrTimeout: the agent did not answer within the operation's timeout.
	ErrTimeout = errors.New("agent timeout")
	// ErrUnresolvable: the agent's host name does not resolve.
	ErrUnresolvable = errors.New("agent host does not resolve")
)

// AccessItem is one record of an access page as the agent sends it.
type AccessItem struct {
	ID         string  `json:"id"`
	Time       string  `json:"time"`
	ClientIP   *string `json:"clientIp"`
	Method     *string `json:"method"`
	Host       *string `json:"host"`
	Path       *string `json:"path"`
	Status     *int    `json:"status"`
	DurationMs *int64  `json:"durationMs"`
	SizeBytes  *int64  `json:"sizeBytes"`
	Service    *string `json:"service"`
	Router     *string `json:"router"`
	EntryPoint *string `json:"entryPoint"`
}

// ErrorItem is one record of an error page as the agent sends it.
type ErrorItem struct {
	Time    string  `json:"time"`
	Level   string  `json:"level"`
	Message string  `json:"message"`
	Source  *string `json:"source"`
}

// Page is a page of records as the agent sends it.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// LogFile is one file of the agent's list.
type LogFile struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Compressed bool   `json:"compressed"`
	SizeBytes  *int64 `json:"sizeBytes"`
	ModifiedAt string `json:"modifiedAt"`
}

// LogFileList is the agent's file list.
type LogFileList struct {
	Items []LogFile `json:"items"`
}

// Disk is one configured disk path of the agent's system report.
type Disk struct {
	Path       string  `json:"path"`
	MountPoint *string `json:"mountPoint"`
	TotalBytes *int64  `json:"totalBytes"`
	UsedBytes  *int64  `json:"usedBytes"`
}

// System is the agent's system report.
type System struct {
	Monitoring  string  `json:"monitoring"`
	CollectedAt *string `json:"collectedAt"`
	CPU         struct {
		UsagePercent *float64 `json:"usagePercent"`
		Cores        *int     `json:"cores"`
	} `json:"cpu"`
	Memory struct {
		TotalBytes *int64 `json:"totalBytes"`
		UsedBytes  *int64 `json:"usedBytes"`
	} `json:"memory"`
	Disks []Disk `json:"disks"`
}

// PageQuery is a page request. Empty values are not sent.
type PageQuery struct {
	Cursor string
	Limit  int
	From   time.Time
	To     time.Time
	// Filters are the operation's other parameters, already validated.
	Filters map[string]string
}

func (q PageQuery) values() url.Values {
	v := url.Values{}
	if q.Cursor != "" {
		v.Set("cursor", q.Cursor)
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if !q.From.IsZero() {
		v.Set("from", q.From.UTC().Format(time.RFC3339Nano))
	}
	if !q.To.IsZero() {
		v.Set("to", q.To.UTC().Format(time.RFC3339Nano))
	}
	for k, val := range q.Filters {
		if val != "" {
			v.Set(k, val)
		}
	}
	return v
}

// AccessLogs reads a page of access records.
func (c *Client) AccessLogs(ctx context.Context, q PageQuery) (Page[AccessItem], error) {
	var p Page[AccessItem]
	err := c.getJSON(ctx, OpAccessLogs, q.values(), maxPageBytes, &p)
	return p, err
}

// ErrorLogs reads a page of error records.
func (c *Client) ErrorLogs(ctx context.Context, q PageQuery) (Page[ErrorItem], error) {
	var p Page[ErrorItem]
	err := c.getJSON(ctx, OpErrorLogs, q.values(), maxPageBytes, &p)
	return p, err
}

// LogFiles reads the agent's file list.
func (c *Client) LogFiles(ctx context.Context) (LogFileList, error) {
	var l LogFileList
	err := c.getJSON(ctx, OpLogFiles, nil, maxSmallBytes, &l)
	return l, err
}

// LogFile reads a page of one file's access records. name must already
// match the contract's file name pattern.
func (c *Client) LogFile(ctx context.Context, name, cursor string, limit int) (Page[AccessItem], error) {
	var p Page[AccessItem]
	err := c.getJSON(ctx, OpLogFile+"/"+url.PathEscape(name), PageQuery{Cursor: cursor, Limit: limit}.values(), maxPageBytes, &p)
	return p, err
}

// System reads the agent's system report.
func (c *Client) System(ctx context.Context) (System, error) {
	var s System
	err := c.getJSON(ctx, OpSystem, nil, maxSmallBytes, &s)
	return s, err
}

// getJSON sends one GET with the header allowlist and the agent credential
// and decodes a JSON answer of at most maxBytes, all within
// DefaultOpTimeout. It never follows a redirect and never retries.
func (c *Client) getJSON(ctx context.Context, path string, q url.Values, maxBytes int64, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.opTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(path, q), nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	req.Header = agentHeaders(ctx, "application/json", "", c.token)
	resp, err := c.hc.Do(req)
	if err != nil {
		return c.classifyOpError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		se := &StatusError{Status: resp.StatusCode}
		var body struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&body) == nil && validCode(body.Error) {
			se.Code = body.Error
		}
		if s := resp.Header.Get("Retry-After"); s != "" {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				se.RetryAfter = time.Duration(min(n, 3600)) * time.Second
			}
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return se
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "application/json" {
		return fmt.Errorf("%w: the answer has Content-Type %q", ErrIncompatible, mt)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return c.classifyOpError(ctx, err)
	}
	if int64(len(body)) > maxBytes {
		return fmt.Errorf("%w: the answer is larger than %d bytes", ErrIncompatible, maxBytes)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: the answer is not the operation's JSON", ErrIncompatible)
	}
	return nil
}

func (c *Client) opTimeout() time.Duration {
	if c.opts.OpTimeout > 0 {
		return c.opts.OpTimeout
	}
	return DefaultOpTimeout
}

// classifyOpError turns a transport error into ErrTimeout, ErrUnresolvable
// or ErrUnreachable. The text names the kind of failure, never the URL or
// the token.
func (c *Client) classifyOpError(ctx context.Context, err error) error {
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return fmt.Errorf("%w after %s", ErrTimeout, c.opTimeout())
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &dns) && !dns.IsTimeout:
		return ErrUnresolvable
	default:
		return fmt.Errorf("%w: connection failed", ErrUnreachable)
	}
}

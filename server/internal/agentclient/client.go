// Package agentclient talks to one agent over HTTP: its v1 log stream
// (OpenLogStream), the v3 stream it replaced (StreamAccessLogs) and the
// backoff the dashboard waits between attempts.
//
// Every call takes a context first. The agent's credential goes only into
// the X-Agent-Token header of requests to the agent's own address, never
// into a URL, an error or a log record. Requests carry only the headers in
// AllowedRequestHeaders.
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
	"sync/atomic"
	"time"
)

// FromEnd asks for a stream that starts at the current end of the log.
const FromEnd int64 = -1

// Defaults of Options.
const (
	DefaultConnectTimeout = 5 * time.Second
	DefaultIdleTimeout    = 30 * time.Second
)

// Options bound the client. Zero values take the defaults.
type Options struct {
	// ConnectTimeout bounds the connection, the TLS handshake and the wait
	// for the response headers.
	ConnectTimeout time.Duration
	// IdleTimeout ends a stream that sends nothing, not even a keep-alive
	// comment, for this long. The agent sends one at every flush interval.
	IdleTimeout time.Duration
	// MaxLineBytes and MaxFrameBytes bound what a stream may send.
	MaxLineBytes  int
	MaxFrameBytes int
	// OpTimeout bounds one v1 operation (ops.go); zero means
	// DefaultOpTimeout.
	OpTimeout time.Duration
}

// Errors a call returns, wrapped with detail that never holds the token.
var (
	// ErrUnreachable: no answer from the agent, or the connection broke.
	ErrUnreachable = errors.New("agent unreachable")
	// ErrIncompatible: the agent answered in a form this client cannot read.
	ErrIncompatible = errors.New("agent incompatible")
	// ErrIdleTimeout: an open stream sent nothing for IdleTimeout.
	ErrIdleTimeout = errors.New("agent stream idle")
)

// StatusError is an answer other than 200 from the agent.
type StatusError struct {
	Status int
	// Code is the error code of the agent's JSON error body, when it sent
	// one.
	Code string
	// RetryAfter is the agent's Retry-After, when it sent one (at most an
	// hour).
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("agent answered %d %s", e.Status, http.StatusText(e.Status))
}

// Client is safe for concurrent use.
type Client struct {
	base  *url.URL
	token string
	opts  Options
	tr    *http.Transport
	hc    *http.Client
}

// New returns a client for the agent at baseURL, an http or https URL with
// no user information, query or fragment. An empty token sends no
// credential.
func New(baseURL, token string, o Options) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("agent URL must be an http or https URL with a host")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("agent URL must not hold user information, a query or a fragment")
	}
	if o.ConnectTimeout <= 0 {
		o.ConnectTimeout = DefaultConnectTimeout
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = DefaultIdleTimeout
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: o.ConnectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   o.ConnectTimeout,
		ResponseHeaderTimeout: o.ConnectTimeout,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &Client{
		base:  u,
		token: token,
		opts:  o,
		tr:    tr,
		hc: &http.Client{
			Transport: tr,
			// A redirect would send the request, and with it the token's
			// header, somewhere else; the agent never redirects.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// CloseIdleConnections closes idle connections to the agent.
func (c *Client) CloseIdleConnections() { c.tr.CloseIdleConnections() }

func (c *Client) endpoint(path string, q url.Values) string {
	u := *c.base
	u.Path = singleJoin(u.Path, path)
	u.RawQuery = q.Encode()
	return u.String()
}

func singleJoin(a, b string) string {
	for len(a) > 0 && a[len(a)-1] == '/' {
		a = a[:len(a)-1]
	}
	return a + b
}

// StreamAccessLogs opens the agent's v3 access log stream at a byte
// position, or at FromEnd. The stream ends when ctx ends, when the agent ends
// it, or after IdleTimeout of silence; Close it when done.
func (c *Client) StreamAccessLogs(ctx context.Context, position int64) (*Stream, error) {
	return c.openStream(ctx, "/api/logs/stream", url.Values{"position": {strconv.FormatInt(position, 10)}}, "")
}

// openStream sends a GET for an event stream and checks the answer. resume,
// when set, goes in the Last-Event-ID header.
func (c *Client) openStream(ctx context.Context, path string, q url.Values, resume string) (*Stream, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(path, q), nil)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	req.Header = agentHeaders(ctx, "text/event-stream", resume, c.token)
	resp, err := c.hc.Do(req)
	if err != nil {
		cancel()
		if ctxErr := context.Cause(ctx); ctxErr != nil && errors.Is(err, ctxErr) {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if resp.StatusCode != http.StatusOK {
		se := &StatusError{Status: resp.StatusCode}
		var body struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&body) == nil && validCode(body.Error) {
			se.Code = body.Error
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		cancel()
		return nil, se
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "text/event-stream" {
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("%w: the stream answered with Content-Type %q", ErrIncompatible, mt)
	}
	s := &Stream{body: resp.Body, cancel: cancel, idle: c.opts.IdleTimeout, ctx: ctx}
	s.timer = time.AfterFunc(c.opts.IdleTimeout, func() {
		s.idleHit.Store(true)
		cancel()
	})
	s.dec = NewDecoder(idleReader{s}, c.opts.MaxLineBytes, c.opts.MaxFrameBytes)
	return s, nil
}

// validCode accepts an error code of the contract's form, so nothing else
// from an answer body is kept.
func validCode(s string) bool {
	if s == "" || len(s) > 64 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// Stream is an open agent stream. It is not safe for concurrent use.
type Stream struct {
	ctx     context.Context
	body    io.ReadCloser
	dec     *Decoder
	cancel  context.CancelFunc
	timer   *time.Timer
	idle    time.Duration
	idleHit atomic.Bool
	closed  atomic.Bool
}

// idleReader restarts the idle timer on every read that brought bytes.
type idleReader struct{ s *Stream }

func (r idleReader) Read(p []byte) (int, error) {
	n, err := r.s.body.Read(p)
	if n > 0 {
		r.s.timer.Reset(r.s.idle)
	}
	return n, err
}

// Next returns the next event. When the agent closes the stream between
// frames it returns io.EOF; when the stream breaks it returns an error
// wrapping ErrUnreachable, ErrIdleTimeout, ErrIncompatible (a line or frame
// over the limits) or the context's error.
func (s *Stream) Next() (Frame, error) {
	f, err := s.dec.Next()
	if err == nil {
		return f, nil
	}
	switch {
	case s.idleHit.Load():
		return Frame{}, fmt.Errorf("%w: nothing for %s", ErrIdleTimeout, s.idle)
	case s.ctx.Err() != nil && !s.closed.Load():
		if cause := context.Cause(s.ctx); cause != nil {
			return Frame{}, cause
		}
		return Frame{}, s.ctx.Err()
	case errors.Is(err, io.EOF):
		return Frame{}, io.EOF
	case errors.Is(err, ErrLineTooLong), errors.Is(err, ErrFrameTooLarge):
		return Frame{}, fmt.Errorf("%w: %v", ErrIncompatible, err)
	default:
		return Frame{}, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
}

// Close ends the request to the agent. It is safe to call more than once
// and from another goroutine than Next's.
func (s *Stream) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	s.timer.Stop()
	s.cancel()
	return s.body.Close()
}

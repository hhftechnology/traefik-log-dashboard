// Package agentclient is the CLI's HTTP client for one agent. It sends the
// agent token in the X-Agent-Token header, bounds every request with a
// deadline, retries only transient failures a bounded number of times, and
// stops for good once the agent has refused the token.
package agentclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// TokenHeader carries the agent token. A reverse proxy in front of the
// agent can then own Authorization for its own Basic Auth.
const TokenHeader = "X-Agent-Token"

// Defaults for Options fields left at zero.
const (
	DefaultRequestTimeout = 5 * time.Second
	DefaultMaxAttempts    = 3
	DefaultBaseBackoff    = 250 * time.Millisecond
	DefaultMaxBackoff     = 2 * time.Second
	// MaxRetryAfter is the longest Retry-After the client waits for. A
	// longer one ends the poll; the next poll asks again.
	MaxRetryAfter = 10 * time.Second
	// maxBody bounds how much of an answer is read.
	maxBody = 32 << 20
)

// ErrCredentialRejected means the agent answered 401: the token is wrong,
// expired or revoked. The client makes no further request.
var ErrCredentialRejected = errors.New("credential rejected")

// StatusError is an answer other than 200 that is not a 401.
type StatusError struct {
	Code   int
	Detail string // first line of the body, shortened and redacted
}

func (e *StatusError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("agent answered %d", e.Code)
	}
	return fmt.Sprintf("agent answered %d: %s", e.Code, e.Detail)
}

// Options configure a Client.
type Options struct {
	BaseURL string
	Token   string
	// ProxyUser and ProxyPassword are the Basic Auth credentials of a proxy
	// in front of the agent. They are sent in Authorization and never mixed
	// with the agent token.
	ProxyUser     string
	ProxyPassword string

	RequestTimeout time.Duration // per attempt
	MaxAttempts    int           // attempts per call, retries included
	BaseBackoff    time.Duration
	MaxBackoff     time.Duration
}

// Client talks to one agent. It is safe for concurrent use.
type Client struct {
	base     *url.URL
	opts     Options
	http     *http.Client
	secrets  []string
	rejected atomic.Bool
}

// New checks the options and returns a client.
func New(o Options) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(o.BaseURL, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, errors.New("the agent URL must be an absolute http or https URL")
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = DefaultRequestTimeout
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = DefaultMaxAttempts
	}
	if o.BaseBackoff <= 0 {
		o.BaseBackoff = DefaultBaseBackoff
	}
	if o.MaxBackoff < o.BaseBackoff {
		o.MaxBackoff = max(DefaultMaxBackoff, o.BaseBackoff)
	}
	c := &Client{base: base, opts: o}
	for _, s := range []string{o.Token, o.ProxyPassword} {
		if s != "" {
			c.secrets = append(c.secrets, s)
		}
	}
	c.http = &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: o.RequestTimeout}).DialContext,
			TLSHandshakeTimeout:   o.RequestTimeout,
			ResponseHeaderTimeout: o.RequestTimeout,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		// A redirect would carry the token header to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

// Rejected reports whether the agent has refused the token.
func (c *Client) Rejected() bool { return c.rejected.Load() }

// Get fetches path with query and returns the body of a 200 answer. It
// retries network errors and 502, 503 and 504 up to MaxAttempts in all, and
// never retries a timeout or any other answer.
func (c *Client) Get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	if c.rejected.Load() {
		return nil, c.rejectedErr()
	}
	for attempt := 1; ; attempt++ {
		body, wait, err := c.once(ctx, path, query, true)
		if err == nil {
			return body, nil
		}
		if wait < 0 || attempt >= c.opts.MaxAttempts {
			return nil, err
		}
		t := time.NewTimer(max(wait, c.backoff(attempt)))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// once makes one attempt. wait is -1 when the error must not be retried,
// otherwise the least time to wait first (from Retry-After).
func (c *Client) once(ctx context.Context, path string, query url.Values, withToken bool) ([]byte, time.Duration, error) {
	actx, cancel := context.WithTimeout(ctx, c.opts.RequestTimeout)
	defer cancel()

	u := *c.base
	u.Path = c.base.Path + path
	u.RawQuery, u.Fragment = query.Encode(), ""
	req, err := http.NewRequestWithContext(actx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, -1, errors.New(c.redact(err.Error()))
	}
	req.Header.Set("Accept", "application/json")
	if withToken && c.opts.Token != "" {
		req.Header.Set(TokenHeader, c.opts.Token)
	}
	if c.opts.ProxyUser != "" || c.opts.ProxyPassword != "" {
		req.SetBasicAuth(c.opts.ProxyUser, c.opts.ProxyPassword)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, netWait(ctx, err), c.netErr(ctx, actx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, -1, c.netErr(ctx, actx, err)
	}

	switch code := resp.StatusCode; {
	case code == http.StatusOK:
		return body, 0, nil
	case code == http.StatusUnauthorized && withToken:
		c.rejected.Store(true)
		return nil, -1, c.rejectedErr()
	case code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout:
		return nil, retryAfter(resp.Header.Get("Retry-After")), c.statusErr(code, body)
	default:
		return nil, -1, c.statusErr(code, body)
	}
}

func (c *Client) rejectedErr() error {
	return fmt.Errorf("%w: the agent refused the token; restart with a new one", ErrCredentialRejected)
}

func (c *Client) statusErr(code int, body []byte) error {
	line, _, _ := strings.Cut(strings.TrimSpace(string(body)), "\n")
	line = c.redact(strings.TrimSpace(line))
	if r := []rune(line); len(r) > 200 {
		line = string(r[:200]) + "…"
	}
	return &StatusError{Code: code, Detail: line}
}

// netWait decides whether a transport error is retried: not when the
// caller gave up and not after a timeout, which already used the deadline.
func netWait(ctx context.Context, err error) time.Duration {
	if ctx.Err() != nil || isTimeout(err) {
		return -1
	}
	return 0
}

// isTimeout reports a deadline from the attempt's context or one of the
// transport's own timeouts, which share its length.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

func (c *Client) netErr(ctx, actx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case actx.Err() != nil || isTimeout(err):
		return fmt.Errorf("the agent at %s did not answer within %s", c.base.Host, c.opts.RequestTimeout)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("the agent at %s can't be reached: %s", c.base.Host, c.redact(err.Error()))
}

// backoff is the capped exponential delay before the next attempt, with
// jitter in its upper half.
func (c *Client) backoff(attempt int) time.Duration {
	d := c.opts.BaseBackoff << (attempt - 1)
	if d <= 0 || d > c.opts.MaxBackoff {
		d = c.opts.MaxBackoff
	}
	return d/2 + rand.N(d/2+1)
}

// retryAfter reads a Retry-After header in seconds or as an HTTP date. It
// returns -1 when the wait asked for is longer than MaxRetryAfter.
func retryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	var d time.Duration
	if s, err := strconv.Atoi(v); err == nil {
		d = time.Duration(s) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = time.Until(t)
	}
	switch {
	case d > MaxRetryAfter:
		return -1
	case d < 0:
		return 0
	}
	return d
}

// redact removes the token and the proxy password from s.
func (c *Client) redact(s string) string {
	for _, secret := range c.secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	return s
}

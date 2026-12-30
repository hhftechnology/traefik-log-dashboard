package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
)

// Agent routes the prober calls.
const (
	// agentLivePath needs no token and sits outside the agent's rate
	// limiter.
	agentLivePath = "/api/v1/health/live"
	// agentStatusPath needs the token. Agents before T11.5 answer 404,
	// and the token is then not confirmed until the agent has the route.
	agentStatusPath = "/api/v1/status"
)

// HTTPProber checks an agent over HTTP: its liveness route first, then,
// when that answers, its authenticated status route to confirm the token.
// It never retries and never follows a redirect.
type HTTPProber struct {
	client *http.Client
}

// NewHTTPProber returns a prober whose connection attempts are bounded by
// timeout. The caller's context bounds each whole check.
func NewHTTPProber(timeout time.Duration) *HTTPProber {
	if timeout <= 0 {
		timeout = DefaultCheckTimeout
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: timeout}).DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConnsPerHost:   1,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &HTTPProber{client: &http.Client{
		Transport: tr,
		// A redirect would carry the token's header somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Probe implements Prober.
func (p *HTTPProber) Probe(ctx context.Context, t Target) Result {
	base, err := url.Parse(t.URL)
	if err != nil || base.Host == "" {
		return failed(StatusOffline, CodeUnreachable, "the agent URL can't be used")
	}
	host := base.Hostname()

	start := time.Now()
	code, _, err := p.get(ctx, base, agentLivePath, "")
	latency := time.Since(start)
	if err != nil {
		return classify(ctx, err, host)
	}
	switch {
	case code == http.StatusNotFound || code == http.StatusMethodNotAllowed:
		r := failed(StatusOffline, CodeIncompatible, fmt.Sprintf(
			"the agent at %s has no %s route; it may run a version older than v4", host, agentLivePath))
		r.Latency, r.LatencyOK = latency, true
		return r
	case code != http.StatusOK:
		r := failed(StatusOffline, CodeUnreachable, fmt.Sprintf("the agent at %s answered %d to its health check", host, code))
		r.Latency, r.LatencyOK = latency, true
		return r
	}

	// The liveness route needs no token and says only that the process
	// serves. Whether the dashboard can use the agent is what the
	// authenticated status route answers.
	r := p.probeStatus(ctx, base, host, t.Token)
	r.Latency, r.LatencyOK = latency, true
	return r
}

// probeStatus checks the authenticated status route of an agent that
// answered its liveness check.
func (p *HTTPProber) probeStatus(ctx context.Context, base *url.URL, host, token string) Result {
	code, body, err := p.get(ctx, base, agentStatusPath, token)
	if err != nil {
		return classify(ctx, err, host)
	}
	switch code {
	case http.StatusOK:
		st, err := readStatus(body)
		if err != nil {
			return failed(StatusOffline, CodeUnreachable, fmt.Sprintf("the agent at %s sent a status answer the dashboard can't read", host))
		}
		return Result{Status: StatusOnline,
			Version: printable(st.Version, maxVersionLen), APIVersion: printable(st.APIVersion, maxAPIVersionLen)}
	case http.StatusUnauthorized, http.StatusForbidden:
		return failed(StatusUnauthorized, CodeUnauthorized, fmt.Sprintf("the agent at %s refused the dashboard's token", host))
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusTooManyRequests:
		// An agent without the route, or one whose rate limiter is busy
		// with the dashboard's own reads: it works, and the token is not
		// confirmed by this check.
		return Result{Status: StatusOnline}
	default:
		return failed(StatusOffline, CodeUnreachable, fmt.Sprintf("the agent at %s is running but answered %d to its status check", host, code))
	}
}

// maxStatusBody bounds how much of the status answer is read.
const maxStatusBody = 1 << 20

// maxVersionLen and maxAPIVersionLen are the contract's maxLength for an
// agent's version and API version.
const (
	maxVersionLen    = 64
	maxAPIVersionLen = 32
)

// agentStatus is what the checker reads from an agent's status answer.
// Version and APIVersion (T23.1, T23.2) are dropped when they are not short
// printable words.
type agentStatus struct {
	Version    string `json:"version"`
	APIVersion string `json:"apiVersion"`
}

// readStatus parses a status answer, which must be a JSON object.
func readStatus(body []byte) (agentStatus, error) {
	var st *agentStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return agentStatus{}, err
	}
	if st == nil {
		return agentStatus{}, errors.New("empty status")
	}
	return *st, nil
}

// printable returns s when it is at most limit bytes of printable ASCII
// without spaces, and "" otherwise.
func printable(s string, limit int) string {
	if len(s) > limit {
		return ""
	}
	for _, c := range s {
		if c <= ' ' || c > '~' {
			return ""
		}
	}
	return s
}

// get sends one GET and returns the status code and up to maxStatusBody
// bytes of the body. The rest is drained up to a small bound so the
// connection can be reused.
func (p *HTTPProber) get(ctx context.Context, base *url.URL, path, token string) (int, []byte, error) {
	u := *base
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery, u.Fragment = "", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		// The agent credential goes in X-Agent-Token, never Authorization,
		// so a proxy in front of the agent can own Authorization (T09.8).
		req.Header.Set(agentclient.AgentTokenHeader, token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStatusBody))
	if err != nil {
		return 0, nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, body, nil
}

func failed(status, code, msg string) Result {
	return Result{Status: status, Code: code, Message: msg}
}

// classify turns a transport error into a typed result. The message names
// the host, never the URL, its user information or the token.
func classify(ctx context.Context, err error, host string) Result {
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns) && (dns.IsNotFound || !dns.IsTimeout):
		return failed(StatusOffline, CodeUnresolvable, fmt.Sprintf(
			"the agent host %q does not resolve; check the agent URL and the service or container name", host))
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || isTimeout(err):
		return failed(StatusOffline, CodeTimeout, fmt.Sprintf("the agent at %s did not answer in time", host))
	default:
		return failed(StatusOffline, CodeUnreachable, fmt.Sprintf("the agent at %s can't be reached: %s", host, reason(err)))
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// reason names the kind of failure without echoing the URL.
func reason(err error) string {
	var op *net.OpError
	switch {
	case errors.As(err, &op) && op.Op == "dial":
		if strings.Contains(op.Err.Error(), "refused") {
			return "connection refused"
		}
		return "connection failed"
	case strings.Contains(err.Error(), "tls:") || strings.Contains(err.Error(), "x509:"):
		return "TLS handshake failed"
	default:
		return "connection failed"
	}
}

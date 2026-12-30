package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// healthStore opens a SQLite store with n environment agents,
// agent-env-1 to agent-env-n, at synthetic hosts.
func healthStore(t *testing.T, n int) store.Agents {
	t.Helper()
	s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: t.TempDir(), InstallID: installID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	in := make([]store.EnvAgent, n)
	for i := range in {
		in[i] = store.EnvAgent{ID: fmt.Sprintf("agent-env-%d", i+1), Name: fmt.Sprintf("Agent %d", i+1),
			URL: fmt.Sprintf("http://agent-%d.test:5000", i+1)}
	}
	if _, err := s.Agents().SyncEnv(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	return s.Agents()
}

// fakeClock is a clock tests move by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// proberFunc adapts a function to Prober.
type proberFunc func(ctx context.Context, t Target) Result

func (f proberFunc) Probe(ctx context.Context, t Target) Result { return f(ctx, t) }

func noJitter(d time.Duration) time.Duration { return d }

// TestHealthCheckerBoundedConcurrency: 40 due agents never get more than
// Concurrency checks at once.
func TestHealthCheckerBoundedConcurrency(t *testing.T) {
	var inFlight, peak atomic.Int64
	release := make(chan struct{})
	started := make(chan struct{}, 64)
	c := NewChecker(CheckerOptions{
		Agents: healthStore(t, 40),
		Prober: proberFunc(func(ctx context.Context, _ Target) Result {
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			started <- struct{}{}
			<-release
			inFlight.Add(-1)
			return Result{Status: StatusOnline}
		}),
	})
	ctx := context.Background()
	if err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { c.RunDue(ctx); close(done) }()
	for range DefaultConcurrency {
		<-started
	}
	time.Sleep(50 * time.Millisecond) // a ninth check would start now
	if got := inFlight.Load(); got != DefaultConcurrency {
		t.Fatalf("%d checks in flight, want %d", got, DefaultConcurrency)
	}
	close(release)
	<-done
	if p := peak.Load(); p > DefaultConcurrency {
		t.Fatalf("peak %d checks in flight, want at most %d", p, DefaultConcurrency)
	}
	if n := c.Summary(); !n.Checked || n.Reachable != 40 {
		t.Fatalf("summary %+v, want 40 reachable", n)
	}
}

// TestHealthCheckerBackoffNoStorm: 50 agents that never answer, checked
// for an hour of a fake clock, cost a bounded number of requests: the
// wait doubles from 30s to the 5-minute cap, and a check never retries.
func TestHealthCheckerBackoffNoStorm(t *testing.T) {
	clock := newFakeClock()
	var requests atomic.Int64
	var failing atomic.Bool
	failing.Store(true)
	c := NewChecker(CheckerOptions{
		Agents: healthStore(t, 50),
		Now:    clock.Now,
		Jitter: noJitter,
		Prober: proberFunc(func(context.Context, Target) Result {
			requests.Add(1)
			if failing.Load() {
				return failed(StatusOffline, CodeUnreachable, "down")
			}
			return Result{Status: StatusOnline}
		}),
	})
	ctx := context.Background()
	if err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3600 {
		c.RunDue(ctx)
		clock.Add(time.Second)
	}
	// Per agent: checks at 0, 30, 90, 210, 450 s, then every 300 s up to
	// 3,600 s: 5 + 10 = 15. Without backoff it would be 120 each.
	got := requests.Load()
	t.Logf("requests in one hour, 50 failing agents: %d (no backoff: %d)", got, 50*120)
	if got > 50*16 {
		t.Fatalf("%d requests in an hour, want at most %d", got, 50*16)
	}
	n := c.Summary()
	if !n.Checked || n.Unreachable != 50 || n.Reachable != 0 {
		t.Fatalf("summary %+v", n)
	}

	// Recovered agents go back to the normal interval at their next check.
	failing.Store(false)
	for range 301 {
		c.RunDue(ctx)
		clock.Add(time.Second)
	}
	if n := c.Summary(); n.Reachable != 50 {
		t.Fatalf("after recovery: %+v", n)
	}
	before := requests.Load()
	for range 31 {
		c.RunDue(ctx)
		clock.Add(time.Second)
	}
	if d := requests.Load() - before; d != 50 {
		t.Fatalf("%d checks in the 31 s after recovery, want 50", d)
	}
}

// TestManualCheckRateLimited: check-now runs at once, then refuses for
// ManualInterval with the time left; an unknown agent is reported.
func TestManualCheckRateLimited(t *testing.T) {
	clock := newFakeClock()
	var requests atomic.Int64
	ag := healthStore(t, 1)
	c := NewChecker(CheckerOptions{
		Agents: ag,
		Now:    clock.Now,
		Prober: proberFunc(func(context.Context, Target) Result {
			requests.Add(1)
			return Result{Status: StatusOnline}
		}),
	})
	ctx := context.Background()
	res, err := c.CheckNow(ctx, "agent-env-1") // loads the registry itself
	if err != nil || res.Status != StatusOnline || res.CheckedAt.IsZero() {
		t.Fatalf("first: %+v %v", res, err)
	}
	clock.Add(3 * time.Second)
	_, err = c.CheckNow(ctx, "agent-env-1")
	var rl *RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter != 7*time.Second {
		t.Fatalf("second: %v, want rate limited for 7s", err)
	}
	clock.Add(7 * time.Second)
	if _, err := c.CheckNow(ctx, "agent-env-1"); err != nil {
		t.Fatalf("after the interval: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("%d requests, want 2", requests.Load())
	}
	if _, err := c.CheckNow(ctx, "agent-env-9"); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("unknown agent: %v", err)
	}
	// The result is stored with the last-seen time.
	a, err := ag.Get(ctx, "agent-env-1")
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusOnline || a.LastSeen == nil {
		t.Fatalf("stored %q %v", a.Status, a.LastSeen)
	}
}

// TestHealthCheckerRegistryChange: Notify re-reads the registry and checks
// a new agent at once; a removed agent is dropped.
func TestHealthCheckerRegistryChange(t *testing.T) {
	ag := healthStore(t, 1)
	checked := make(chan string, 8)
	c := NewChecker(CheckerOptions{
		Agents:   ag,
		Interval: time.Hour,
		Prober: proberFunc(func(_ context.Context, tg Target) Result {
			checked <- tg.ID
			return Result{Status: StatusOnline}
		}),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	wait := func(want string) {
		t.Helper()
		select {
		case id := <-checked:
			if id != want {
				t.Fatalf("checked %s, want %s", id, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s not checked", want)
		}
	}
	wait("agent-env-1")
	if _, err := ag.SyncEnv(ctx, []store.EnvAgent{{ID: "agent-env-2", Name: "Two", URL: "http://two.test:5000"}}); err != nil {
		t.Fatal(err)
	}
	c.Notify()
	wait("agent-env-2")
	if _, ok := c.Get("agent-env-1"); ok {
		t.Fatal("removed agent still known")
	}
	if n := c.Summary(); n.Configured != 1 {
		t.Fatalf("summary %+v", n)
	}
}

// TestNoAgentsSummary: with no agents the counts are known and zero.
func TestNoAgentsSummary(t *testing.T) {
	c := NewChecker(CheckerOptions{Agents: healthStore(t, 0)})
	if n := c.Summary(); n.Checked {
		t.Fatalf("checked before the registry was read: %+v", n)
	}
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := c.Summary(); !n.Checked || n.Configured != 0 {
		t.Fatalf("summary %+v", n)
	}
}

// agentServer is a fake agent: live answers liveStatus, status answers
// statusStatus unless the token matches.
func agentServer(t *testing.T, liveStatus, statusStatus int, token string) (*httptest.Server, *atomic.Value) {
	t.Helper()
	var liveAuth atomic.Value
	liveAuth.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case agentLivePath:
			liveAuth.Store(r.Header.Get("X-Agent-Token") + r.Header.Get("Authorization"))
			w.WriteHeader(liveStatus)
		case agentStatusPath:
			if token != "" && r.Header.Get("X-Agent-Token") == token && r.Header.Get("Authorization") == "" {
				_, _ = io.WriteString(w, `{"status":"ok"}`)
				return
			}
			w.WriteHeader(statusStatus)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &liveAuth
}

func TestHTTPProber(t *testing.T) {
	ctx := context.Background()
	p := NewHTTPProber(time.Second)

	srv, liveAuth := agentServer(t, http.StatusOK, http.StatusNotFound, "")
	res := p.Probe(ctx, Target{ID: "a", URL: srv.URL, Token: "tok-secret"})
	if res.Status != StatusOnline || res.Code != "" || !res.LatencyOK {
		t.Errorf("agent without status route: %+v", res)
	}
	if liveAuth.Load() != "" {
		t.Error("token sent to the liveness route")
	}

	srv, _ = agentServer(t, http.StatusOK, http.StatusUnauthorized, "right")
	res = p.Probe(ctx, Target{ID: "a", URL: srv.URL, Token: "wrong-secret"})
	if res.Status != StatusUnauthorized || res.Code != CodeUnauthorized {
		t.Errorf("wrong token: %+v", res)
	}
	if strings.Contains(res.Message, "wrong-secret") {
		t.Error("message holds the token")
	}
	res = p.Probe(ctx, Target{ID: "a", URL: srv.URL, Token: "right"})
	if res.Status != StatusOnline {
		t.Errorf("right token: %+v", res)
	}

	srv, _ = agentServer(t, http.StatusNotFound, http.StatusNotFound, "")
	res = p.Probe(ctx, Target{ID: "a", URL: srv.URL})
	if res.Code != CodeIncompatible || res.Status != StatusOffline {
		t.Errorf("v3 agent: %+v", res)
	}

	srv, _ = agentServer(t, http.StatusTooManyRequests, http.StatusOK, "")
	res = p.Probe(ctx, Target{ID: "a", URL: srv.URL})
	if res.Code != CodeUnreachable {
		t.Errorf("429 on liveness: %+v", res)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	res = p.Probe(ctx, Target{ID: "a", URL: "http://" + addr})
	if res.Code != CodeUnreachable || !strings.Contains(res.Message, "refused") {
		t.Errorf("nothing listening: %+v", res)
	}
}

// TestHTTPProberStatusFailure: an agent that answers its liveness route but
// not its authenticated status route is not online.
func TestHTTPProberStatusFailure(t *testing.T) {
	const token = "tok-secret"
	reply := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
	}
	for _, tc := range []struct {
		name   string
		status http.HandlerFunc
		want   string
		code   string
	}{
		{"ok", reply(200, `{"status":"ok"}`), StatusOnline, ""},
		{"long body", reply(200, `{"status":"ok","sources":["`+strings.Repeat("x", 128<<10)+`"]}`), StatusOnline, ""},
		{"no status route", reply(404, ""), StatusOnline, ""},
		{"rate limited", reply(429, ""), StatusOnline, ""},
		{"unauthorized", reply(401, ""), StatusUnauthorized, CodeUnauthorized},
		{"forbidden", reply(403, ""), StatusUnauthorized, CodeUnauthorized},
		{"internal error", reply(500, "tok-secret"), StatusOffline, CodeUnreachable},
		{"unavailable", reply(503, ""), StatusOffline, CodeUnreachable},
		{"redirect", reply(302, ""), StatusOffline, CodeUnreachable},
		{"empty body", reply(200, ""), StatusOffline, CodeUnreachable},
		{"not JSON", reply(200, "<html>sign in</html>"), StatusOffline, CodeUnreachable},
		{"JSON null", reply(200, `null`), StatusOffline, CodeUnreachable},
		{"connection closed", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, StatusOffline, CodeUnreachable},
		{"no answer", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, StatusOffline, CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			mux.HandleFunc(agentLivePath, func(http.ResponseWriter, *http.Request) {})
			mux.HandleFunc(agentStatusPath, tc.status)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			res := NewHTTPProber(5*time.Second).Probe(ctx, Target{ID: "a", URL: srv.URL, Token: token})
			if res.Status != tc.want || res.Code != tc.code || !res.LatencyOK {
				t.Fatalf("%+v, want %s %q with a latency", res, tc.want, tc.code)
			}
			if (res.Message == "") != (tc.code == "") || strings.Contains(res.Message, token) {
				t.Fatalf("message %q", res.Message)
			}
		})
	}
}

func TestHTTPProberTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res := NewHTTPProber(5*time.Second).Probe(ctx, Target{ID: "a", URL: srv.URL})
	if res.Code != CodeTimeout || res.LatencyOK {
		t.Fatalf("slow agent: %+v", res)
	}
}

// TestUnresolvableAgentHostError: a host name that does not resolve, such
// as a renamed Compose service, is agent_unresolvable and names the host
// (#230). The URL's user information never appears.
func TestUnresolvableAgentHostError(t *testing.T) {
	p := NewHTTPProber(time.Second)
	tr := p.client.Transport.(*http.Transport)
	tr.Proxy = nil
	tr.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		return nil, &net.OpError{Op: "dial", Net: "tcp",
			Err: &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}}
	}
	res := p.Probe(context.Background(), Target{ID: "a", URL: "http://traefik-agent:5000"})
	if res.Code != CodeUnresolvable || res.Status != StatusOffline {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(res.Message, `"traefik-agent"`) {
		t.Fatalf("message %q does not name the host", res.Message)
	}
}

// TestDisabledAgentNotChecked: an agent a user disabled is not checked in
// the background, and is checked again at once when it is enabled.
func TestDisabledAgentNotChecked(t *testing.T) {
	ag := healthStore(t, 0)
	ctx := context.Background()
	a, err := ag.Create(ctx, store.NewAgent{Name: "off", URL: "http://off.test:5000", Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var probes atomic.Int64
	clock := newFakeClock()
	c := NewChecker(CheckerOptions{
		Agents: ag, Interval: time.Minute, Now: clock.Now, Jitter: noJitter,
		Prober: proberFunc(func(context.Context, Target) Result {
			probes.Add(1)
			return Result{Status: StatusOnline}
		}),
	})
	if err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		c.RunDue(ctx)
		clock.Add(time.Hour)
	}
	if n := probes.Load(); n != 0 {
		t.Fatalf("disabled agent probed %d times", n)
	}
	on := true
	if _, err := ag.Update(ctx, a.ID, store.AgentPatch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	c.RunDue(ctx)
	if n := probes.Load(); n != 1 {
		t.Fatalf("enabled agent probed %d times, want 1", n)
	}
}

// TestServiceNotifiesChanges: every change through the service tells the
// checker; a dry-run import and a refused change do not.
func TestServiceNotifiesChanges(t *testing.T) {
	ag := healthStore(t, 1)
	var n int
	s := &Service{Agents: ag, Changed: func() { n++ }}
	ctx := context.Background()
	a, err := s.Create(ctx, Input{Name: "a", URL: "http://a.test:5000"})
	if err != nil {
		t.Fatal(err)
	}
	name := "renamed"
	if _, err := s.Update(ctx, a.ID, Change{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "agent-env-1", Change{Name: &name}); !errors.Is(err, store.ErrImmutable) {
		t.Fatalf("env update = %v", err)
	}
	if _, err := s.Import(ctx, []Input{{Name: "b", URL: "http://b.test:5000"}}, store.ImportOptions{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("notified %d times after create, update and refusals, want 2", n)
	}
	if _, err := s.Import(ctx, []Input{{Name: "b", URL: "http://b.test:5000"}}, store.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bulk(ctx, store.BulkDisable, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("notified %d times, want 5", n)
	}
}

// TestHTTPProberReadsVersion: an agent's status answer gives the version
// and API version the health result reports (T23.1, T23.2); a missing,
// overlong or unprintable one is dropped.
func TestHTTPProberReadsVersion(t *testing.T) {
	for _, tc := range []struct{ body, want, wantAPI string }{
		{`{"status":"ok","version":"v4.0.0","revision":"0123","apiVersion":"1.0.0"}`, "v4.0.0", "1.0.0"},
		{`{"status":"ok"}`, "", ""},
		{`{"version":"` + strings.Repeat("9", 65) + `","apiVersion":"` + strings.Repeat("1", 33) + `"}`, "", ""},
		{`{"version":"v4 0","apiVersion":"1.0.0"}`, "", "1.0.0"},
		{`{"version":"v4.0.0","apiVersion":"1.0\n"}`, "v4.0.0", ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == agentStatusPath {
				_, _ = io.WriteString(w, tc.body)
			}
		}))
		res := NewHTTPProber(time.Second).Probe(context.Background(), Target{ID: "a", URL: srv.URL, Token: "synthetic-token"})
		srv.Close()
		if res.Status != StatusOnline || res.Version != tc.want || res.APIVersion != tc.wantAPI {
			t.Errorf("%s: %+v, want version %q and API version %q", tc.body, res, tc.want, tc.wantAPI)
		}
	}
}

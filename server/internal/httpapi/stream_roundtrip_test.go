//go:build testauth

package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/streamcheck"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/testauth"
)

const agentID = "agent-1"

// roundTripGrace is the hub's grace period in these tests.
const roundTripGrace = 200 * time.Millisecond

// TestDashboardStreamRoundTrip runs the real agent binary on a numbered
// log, streams it through the dashboard to two readers signed in with a
// disposable test identity, and checks ordering, the contract, that both
// readers share one agent request, that one reader leaving does not disturb
// the other, and that the agent request ends within a second of the hub's
// grace period after the last reader leaves.
func TestDashboardStreamRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the agent")
	}
	checkNoGoroutineLeak(t)
	suite := loadSuite(t)

	dir := t.TempDir()
	logPath := filepath.Join(dir, "access.log")
	if err := os.WriteFile(logPath, []byte(streamcheck.AccessLines(1, 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, agentToken := testauth.New()
	agentURL := startAgent(t, dir, logPath, agentToken)
	proxy := newCountingProxy(t, agentURL)

	authn, userToken := testauth.New()
	var logs syncBuffer
	dash := newDashboard(t, proxy.URL(), agentToken, authn, &logs)

	a := openReader(t, suite, dash.URL, userToken)
	b := openReader(t, suite, dash.URL, userToken)
	waitFor(t, "the shared agent request to open", 5*time.Second, func() bool { return proxy.Active() == 1 })

	opened := time.Now()
	appendLines(t, logPath, 1001, 1100)
	a.expectLogs(t, "A", 1001, 1100)
	b.expectLogs(t, "B", 1001, 1100)
	t.Logf("time to the 100th record on both readers: %s", time.Since(opened).Round(time.Millisecond))
	// A checkpoint follows each batch, after its last record.
	waitFor(t, "a checkpoint on both readers", 5*time.Second, func() bool {
		return a.checkpoints.Load() > 0 && b.checkpoints.Load() > 0
	})

	a.close()
	appendLines(t, logPath, 1101, 1110)
	b.expectLogs(t, "B", 1101, 1110)

	if n := proxy.Total(); n != 1 {
		t.Errorf("two readers made %d agent requests, want 1", n)
	}
	closed := time.Now()
	b.close()
	waitFor(t, "the agent request to end", roundTripGrace+time.Second, func() bool { return proxy.Active() == 0 })
	t.Logf("agent request ended %s after the last reader left (grace %s)", time.Since(closed).Round(time.Millisecond), roundTripGrace)

	dash.Close()
	for _, secret := range []string{agentToken, userToken} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("a token reached the log:\n%s", logs.String())
		}
	}
	if !strings.Contains(logs.String(), `"msg":"stream ended"`) {
		t.Errorf("the log has no stream record:\n%s", logs.String())
	}
}

// TestSharedUpstreamRealAgent opens ten readers on the real agent and
// checks that the dashboard reads the agent over one connection and that
// every reader gets every numbered record once, in order.
func TestSharedUpstreamRealAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the agent")
	}
	checkNoGoroutineLeak(t)
	suite := loadSuite(t)

	dir := t.TempDir()
	logPath := filepath.Join(dir, "access.log")
	if err := os.WriteFile(logPath, []byte(streamcheck.AccessLines(1, 10)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, agentToken := testauth.New()
	proxy := newCountingProxy(t, startAgent(t, dir, logPath, agentToken))
	authn, userToken := testauth.New()
	dash := newDashboard(t, proxy.URL(), agentToken, authn, io.Discard)

	readers := make([]*reader, 10)
	for i := range readers {
		readers[i] = openReader(t, suite, dash.URL, userToken)
	}
	appendLines(t, logPath, 11, 210)
	for i, r := range readers {
		r.expectLogs(t, fmt.Sprintf("R%d", i), 11, 210)
	}
	if n := proxy.Total(); n != 1 {
		t.Errorf("the dashboard opened %d agent requests for 10 readers, want 1", n)
	}
	for _, r := range readers {
		r.close()
	}
	waitFor(t, "the agent request to end after the grace period", 5*time.Second, func() bool { return proxy.Active() == 0 })
	dash.Close()
}

// TestStreamRejectsWithoutCredentials checks that a caller without a valid
// test identity gets the contract's 401 and that the agent is never called.
func TestStreamRejectsWithoutCredentials(t *testing.T) {
	checkNoGoroutineLeak(t)
	suite := loadSuite(t)
	var calls atomic.Int64
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(agent.Close)
	authn, _ := testauth.New()
	dash := newDashboard(t, agent.URL, "agent-token", authn, io.Discard)

	for name, header := range map[string]string{
		"no header":    "",
		"wrong token":  "Bearer not-the-test-token",
		"wrong scheme": "Basic dXNlcjpwYXNz",
		"empty bearer": "Bearer ",
		"no space":     "Bearerx",
	} {
		t.Run(name, func(t *testing.T) {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, dash.URL+streamPath(agentID), nil)
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			resp, err := dash.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body %s", resp.StatusCode, body)
			}
			if err := suite.ValidateError(body); err != nil {
				t.Errorf("body %s does not match the Error schema: %v", body, err)
			}
			var e struct{ Error string }
			_ = json.Unmarshal(body, &e)
			if e.Error != "unauthorized" {
				t.Errorf("error = %q, want unauthorized", e.Error)
			}
			if got := resp.Header.Get("WWW-Authenticate"); got == "" {
				t.Error("no WWW-Authenticate header")
			}
		})
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the agent was called %d times", n)
	}
}

func streamPath(agent string) string { return "/api/v1/agents/" + agent + "/logs/stream" }

// --- dashboard ------------------------------------------------------------

type dashboard struct {
	*httptest.Server
	client *agentclient.Client
	stream *stream.Handler
	done   chan struct{}
	once   sync.Once
}

// Close stops the dashboard as a shutdown does: open streams end, the hubs
// stop and their agent requests close.
func (d *dashboard) Close() {
	d.once.Do(func() {
		close(d.done)
		d.CloseClientConnections()
		d.Server.Close()
		d.stream.Hubs().Wait()
		d.client.CloseIdleConnections()
	})
}

// newDashboard serves the API with one configured agent and the test
// authenticator.
func newDashboard(t *testing.T, agentURL, agentToken string, authn *testauth.Authenticator, logs io.Writer) *dashboard {
	t.Helper()
	client, err := agentclient.New(agentURL, agentToken, agentclient.Options{
		ConnectTimeout: 2 * time.Second,
		IdleTimeout:    5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	log := logging.New(logs, slog.LevelDebug)
	done := make(chan struct{})
	sh := stream.New(stream.Options{
		Auth:         authn,
		Agent:        &stream.Agent{ID: agentID, Client: client},
		Logger:       log,
		PingInterval: time.Second,
		MaxDuration:  time.Minute,
		Hub:          stream.HubOptions{Grace: roundTripGrace},
		Done:         done,
	})
	h := httpapi.NewHandler(httpapi.Options{Logger: log, MaxBodyBytes: 1 << 20, Stream: sh})
	d := &dashboard{Server: httptest.NewServer(h), client: client, stream: sh, done: done}
	t.Cleanup(d.Close)
	return d
}

// --- readers --------------------------------------------------------------

// reader is one client of the dashboard stream. It checks every frame
// against the contract and passes log records on.
type reader struct {
	cancel      context.CancelFunc
	records     chan logEvent
	errs        chan error
	checkpoints atomic.Int64
	done        chan struct{}
}

type logEvent struct {
	Seq    int64 `json:"seq"`
	Record struct {
		RequestPath *string `json:"requestPath"`
	} `json:"record"`
}

func openReader(t *testing.T, suite *streamcheck.Suite, base, token string) *reader {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+streamPath(agentID), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	for name, want := range map[string]string{
		"Content-Type": "text/event-stream; charset=utf-8", "Cache-Control": "no-store", "X-Accel-Buffering": "no",
	} {
		if got := resp.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	r := &reader{cancel: cancel, records: make(chan logEvent, 2048), errs: make(chan error, 1), done: make(chan struct{})}
	check := suite.NewStream(resp.Header.Get("X-Request-Id"))
	dec := agentclient.NewDecoder(resp.Body, agentclient.DefaultMaxLineBytes, agentclient.DefaultMaxFrameBytes)
	dec.KeepComments = true
	opened := make(chan struct{})
	go func() {
		defer close(r.done)
		defer func() { _ = resp.Body.Close() }()
		var once sync.Once
		for {
			f, err := dec.Next()
			if err != nil {
				if ctx.Err() == nil {
					r.errs <- fmt.Errorf("read: %w", err)
				}
				return
			}
			if f.IsComment() {
				if f.Comment == "stream opened" {
					once.Do(func() { close(opened) })
				}
				continue
			}
			if err := check.Check(streamcheck.Frame{Event: f.Event, Data: f.Data, ID: f.ID, HasID: f.HasID}); err != nil {
				r.errs <- fmt.Errorf("frame %s %s: %w", f.Event, f.Data, err)
				return
			}
			switch f.Event {
			case "log":
				var ev logEvent
				if err := json.Unmarshal([]byte(f.Data), &ev); err != nil {
					r.errs <- err
					return
				}
				r.records <- ev
			case "checkpoint":
				r.checkpoints.Add(1)
			default:
				r.errs <- fmt.Errorf("unexpected %s event: %s", f.Event, f.Data)
				return
			}
		}
	}()
	select {
	case <-opened:
	case err := <-r.errs:
		r.close()
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		r.close()
		t.Fatal("the stream did not open")
	}
	t.Cleanup(r.close)
	return r
}

// expectLogs waits for the records numbered from through to, in order.
func (r *reader) expectLogs(t *testing.T, name string, from, to int) {
	t.Helper()
	for n := from; n <= to; n++ {
		select {
		case ev := <-r.records:
			if ev.Record.RequestPath == nil || *ev.Record.RequestPath != streamcheck.RequestPath(n) {
				t.Fatalf("reader %s: got %v, want %s (seq %d)", name, ev.Record.RequestPath, streamcheck.RequestPath(n), ev.Seq)
			}
		case err := <-r.errs:
			t.Fatalf("reader %s: %v", name, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("reader %s: no record %s", name, streamcheck.RequestPath(n))
		}
	}
}

func (r *reader) close() {
	r.cancel()
	<-r.done
}

// --- agent ----------------------------------------------------------------

// buildAgent builds the agent from this repository into a temporary
// directory.
func buildAgent(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	src := filepath.Join(filepath.Dir(file), "..", "..", "..", "agent")
	bin := filepath.Join(t.TempDir(), "agent")
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go command is not on PATH: %v", err)
	}
	cmd := exec.Command(goTool, "build", "-o", bin, "./cmd/agent")
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the agent: %v\n%s", err, msg)
	}
	return bin
}

// startAgent runs the agent on a free local port, reading logPath, and
// returns its URL once it answers.
func startAgent(t *testing.T, dir, logPath, token string) string {
	t.Helper()
	bin := buildAgent(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	errPath := filepath.Join(dir, "traefik.log")
	if err := os.WriteFile(errPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	cmd.Env = []string{
		"PORT=" + fmt.Sprint(port),
		"TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=" + logPath,
		"TRAEFIK_LOG_DASHBOARD_ERROR_PATH=" + errPath,
		"TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN=" + token,
		"TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING=false",
		"TRAEFIK_LOG_DASHBOARD_STREAM_FLUSH_INTERVAL_MS=50",
		"POSITION_FILE=" + filepath.Join(dir, "position"),
		"RATE_LIMIT_RPM=100000",
	}
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("agent output:\n%s", out.String())
		}
	})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	tr := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(tr.CloseIdleConnections)
	c := &http.Client{Timeout: time.Second, Transport: tr}
	waitFor(t, "the agent to answer", 15*time.Second, func() bool {
		resp, err := c.Get(base + "/api/logs/status")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	return base
}

// countingProxy forwards to the agent and counts the requests in flight, so
// a test sees when the dashboard ends an agent request.
type countingProxy struct {
	srv    *httptest.Server
	active atomic.Int64
	total  atomic.Int64
}

func newCountingProxy(t *testing.T, target string) *countingProxy {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{}
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.FlushInterval = -1
	rp.Transport = tr
	p := &countingProxy{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.total.Add(1)
		p.active.Add(1)
		defer p.active.Add(-1)
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		p.srv.CloseClientConnections()
		p.srv.Close()
		tr.CloseIdleConnections()
	})
	return p
}

func (p *countingProxy) URL() string   { return p.srv.URL }
func (p *countingProxy) Active() int64 { return p.active.Load() }
func (p *countingProxy) Total() int64  { return p.total.Load() }

// --- helpers --------------------------------------------------------------

func loadSuite(t *testing.T) *streamcheck.Suite {
	t.Helper()
	s, err := streamcheck.Load()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func appendLines(t *testing.T, path string, from, to int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriter(f)
	_, _ = w.WriteString(streamcheck.AccessLines(from, to))
	if err := w.Flush(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", limit, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// checkNoGoroutineLeak fails the test when, after its cleanups, more
// goroutines run than before it started. It is registered first so it runs
// last.
func checkNoGoroutineLeak(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		http.DefaultClient.CloseIdleConnections()
		deadline := time.Now().Add(5 * time.Second)
		for {
			now := runtime.NumGoroutine()
			if now <= before {
				t.Logf("goroutines: %d before, %d after", before, now)
				return
			}
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				t.Errorf("goroutine leak: %d before, %d after\n%s", before, now, buf[:n])
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

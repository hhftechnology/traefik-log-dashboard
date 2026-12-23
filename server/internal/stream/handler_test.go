package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/streamcheck"
)

const (
	testAgent = "agent-1"
	userToken = "user-token-for-tests"
)

// tokenAuth accepts one bearer token. It stands in for the testauth package
// so these tests run without build tags.
type tokenAuth string

func (t tokenAuth) Authenticate(r *http.Request) (auth.Principal, error) {
	if tok, ok := auth.BearerToken(r); ok && tok == string(t) {
		return auth.Principal{ID: "tester"}, nil
	}
	return auth.Principal{}, auth.ErrUnauthenticated
}

// --- fake v3 agent ----------------------------------------------------------

// fakeAgent speaks the v3 agent's stream: ": stream-start", then whatever
// the test sends on the request's channel, flushed as sent. Closing the
// channel ends the response.
type fakeAgent struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []agentRequest
	conns    chan chan string
	status   int // when not 0, answer this status instead of a stream
}

type agentRequest struct {
	position string
	auth     string
}

func newFakeAgent(t *testing.T) *fakeAgent {
	t.Helper()
	a := &fakeAgent{conns: make(chan chan string, 16)}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.close)
	return a
}

func (a *fakeAgent) setStatus(code int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = code
}

func (a *fakeAgent) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests = append(a.requests, agentRequest{position: r.URL.Query().Get("position"), auth: r.Header.Get("Authorization")})
	status := a.status
	a.mu.Unlock()
	if r.URL.Path != "/api/logs/stream" {
		http.NotFound(w, r)
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, ": stream-start\n\n")
	w.(http.Flusher).Flush()
	ch := make(chan string, 64)
	a.conns <- ch
	for {
		select {
		case <-r.Context().Done():
			return
		case s, ok := <-ch:
			if !ok {
				return
			}
			_, _ = io.WriteString(w, s)
			w.(http.Flusher).Flush()
		}
	}
}

// next returns the channel of the next stream the agent opened.
func (a *fakeAgent) next(t *testing.T) chan string {
	t.Helper()
	select {
	case ch := <-a.conns:
		return ch
	case <-time.After(5 * time.Second):
		t.Fatal("the agent got no stream request")
		return nil
	}
}

func (a *fakeAgent) lastRequest() agentRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requests[len(a.requests)-1]
}

func (a *fakeAgent) requestCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

func (a *fakeAgent) close() {
	a.srv.CloseClientConnections()
	a.srv.Close()
}

// legacyBatch is what the v3 agent writes for lines from through to that
// end at byte position end.
func legacyBatch(from, to int, end int64) string {
	var b strings.Builder
	for n := from; n <= to; n++ {
		b.WriteString("event: log\ndata: " + legacyJSON(n) + "\n\n")
	}
	fmt.Fprintf(&b, "event: cursor\ndata: {\"position\":%d}\n\n", end)
	return b.String()
}

// legacyJSON is the agent's TraefikLog JSON for line n of streamcheck.
func legacyJSON(n int) string {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Add(time.Duration(n) * time.Millisecond)
	b, _ := json.Marshal(map[string]any{
		"kind": "access", "ClientAddr": "192.0.2.10:51234", "ClientHost": "192.0.2.10", "ClientPort": "51234",
		"ClientUsername": "", "DownstreamContentSize": 100 + n, "DownstreamStatus": 200, "Duration": 1500000,
		"OriginContentSize": 100 + n, "OriginDuration": 1000000, "OriginStatus": 200, "Overhead": 500000,
		"RequestAddr": "app.example.com", "RequestContentSize": 0, "RequestCount": n, "RequestHost": "app.example.com",
		"RequestMethod": "GET", "RequestPath": streamcheck.RequestPath(n), "RequestPort": "", "RequestProtocol": "HTTP/1.1",
		"RequestScheme": "https", "RetryAttempts": 0, "RouterName": "app@docker", "ServiceAddr": "192.0.2.20:8080",
		"ServiceName": "app@docker", "ServiceURL": "http://192.0.2.20:8080", "StartLocal": start, "StartUTC": start,
		"entryPointName": "websecure", "RequestUserAgent": "fixture-client/1.0", "request_User-Agent": "fixture-client/1.0",
		"level": "info",
	})
	return string(b)
}

// --- dashboard --------------------------------------------------------------

type harness struct {
	t     *testing.T
	srv   *httptest.Server
	done  chan struct{}
	suite *streamcheck.Suite
	logs  *syncBuffer
}

type harnessOption func(*Options, *agentclient.Options)

func newHarness(t *testing.T, agentURL string, opts ...harnessOption) *harness {
	t.Helper()
	suite, err := streamcheck.Load()
	if err != nil {
		t.Fatal(err)
	}
	co := agentclient.Options{ConnectTimeout: time.Second, IdleTimeout: 5 * time.Second}
	o := Options{
		Auth:         tokenAuth(userToken),
		PingInterval: time.Hour,
		MaxDuration:  time.Hour,
	}
	for _, opt := range opts {
		opt(&o, &co)
	}
	client, err := agentclient.New(agentURL, "agent-secret", co)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, done: make(chan struct{}), suite: suite, logs: &syncBuffer{}}
	o.Agent = &Agent{ID: testAgent, Client: client}
	o.Done = h.done
	o.Logger = logging.New(h.logs, slog.LevelDebug)
	srv := httptest.NewServer(httpapi.NewHandler(httpapi.Options{Logger: o.Logger, MaxBodyBytes: 1 << 20, Stream: New(o)}))
	h.srv = srv
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		client.CloseIdleConnections()
	})
	return h
}

// get sends a stream request with the test token and extra headers.
func (h *harness) get(ctx context.Context, path string, header map[string]string) *http.Response {
	h.t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp
}

// client is one reader of the dashboard stream; every frame is checked
// against the contract as it arrives.
type client struct {
	t      *testing.T
	resp   *http.Response
	dec    *agentclient.Decoder
	check  *streamcheck.Stream
	cancel context.CancelFunc
}

func (h *harness) open(header map[string]string) *client {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	resp := h.get(ctx, "/api/v1/agents/"+testAgent+"/logs/stream", header)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		h.t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	c := &client{t: h.t, resp: resp, dec: agentclient.NewDecoder(resp.Body, 0, 0), cancel: cancel,
		check: h.suite.NewStream(resp.Header.Get("X-Request-Id"))}
	c.dec.KeepComments = true
	h.t.Cleanup(c.close)
	return c
}

func (c *client) close() {
	c.cancel()
	_ = c.resp.Body.Close()
}

// next returns the next event, skipping comments, checked against the
// contract.
func (c *client) next() agentclient.Frame {
	c.t.Helper()
	type result struct {
		f   agentclient.Frame
		err error
	}
	got := make(chan result, 1)
	go func() {
		for {
			f, err := c.dec.Next()
			if err != nil || !f.IsComment() {
				got <- result{f, err}
				return
			}
		}
	}()
	select {
	case r := <-got:
		if r.err != nil {
			c.t.Fatalf("read: %v", r.err)
		}
		if err := c.check.Check(streamcheck.Frame{Event: r.f.Event, Data: r.f.Data, ID: r.f.ID, HasID: r.f.HasID}); err != nil {
			c.t.Fatalf("frame %s %s breaks the contract: %v", r.f.Event, r.f.Data, err)
		}
		return r.f
	case <-time.After(5 * time.Second):
		c.close()
		c.t.Fatal("no event")
		return agentclient.Frame{}
	}
}

// expect reads the next event and checks its name.
func (c *client) expect(event string) map[string]any {
	c.t.Helper()
	f := c.next()
	if f.Event != event {
		c.t.Fatalf("got %s event %s, want %s", f.Event, f.Data, event)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(f.Data), &m); err != nil {
		c.t.Fatal(err)
	}
	m["_id"] = f.ID
	return m
}

func (c *client) expectEOF() {
	c.t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := c.dec.Next()
		done <- err
	}()
	select {
	case err := <-done:
		if err != io.EOF {
			c.t.Fatalf("want the connection to end, got %v", err)
		}
	case <-time.After(5 * time.Second):
		c.close()
		c.t.Fatal("the connection stayed open")
	}
}

func path(m map[string]any) string {
	rec, _ := m["record"].(map[string]any)
	p, _ := rec["requestPath"].(string)
	return p
}

// --- tests ------------------------------------------------------------------

func TestStreamTranslatesBatchesAndCheckpoints(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	up := agent.next(t)
	if got := agent.lastRequest(); got.position != "-1" || got.auth != "Bearer agent-secret" {
		t.Fatalf("agent request = %+v, want position -1 with the agent token", got)
	}
	up <- legacyBatch(1, 3, 3000)
	var first map[string]any
	for n := 1; n <= 3; n++ {
		m := c.expect("log")
		if path(m) != streamcheck.RequestPath(n) {
			t.Fatalf("record %d: path %q", n, path(m))
		}
		if n == 1 {
			first = m
		}
		if m["_id"] != "c1-agent-1-g1-o00003000" {
			t.Errorf("id of a record of the first batch = %v, want the batch end", m["_id"])
		}
	}
	cp := c.expect("checkpoint")
	if cp["cursor"] != "c1-agent-1-g1-o00003000" || cp["seq"] != float64(3) {
		t.Errorf("checkpoint = %v", cp)
	}
	rec := first["record"].(map[string]any)
	want := map[string]any{
		"format": "json", "timestamp": "2026-01-02T03:04:05.001Z", "clientPort": float64(51234),
		"requestPort": nil, "clientUsername": nil, "durationMs": float64(1), "overheadMs": float64(0),
		"downstreamStatus": float64(200), "requestContentBytes": float64(0), "serviceUrl": "http://192.0.2.20:8080",
	}
	for k, v := range want {
		if rec[k] != v {
			t.Errorf("record.%s = %v, want %v", k, rec[k], v)
		}
	}
	if ua := rec["headers"].(map[string]any)["request"].(map[string]any)["User-Agent"]; ua != "fixture-client/1.0" {
		t.Errorf("User-Agent = %v", ua)
	}

	up <- legacyBatch(4, 5, 4000)
	for n := 4; n <= 5; n++ {
		m := c.expect("log")
		if want := fmt.Sprintf("c1-agent-1-g1-o00003000-s%d", n-3); m["_id"] != want {
			t.Errorf("id = %v, want %s", m["_id"], want)
		}
	}
	c.expect("checkpoint")
}

func TestStreamSkipsNonAccessRecordsAndReadsCommonFormat(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	up := agent.next(t)
	common := `{"kind":"access","ClientHost":"198.51.100.7","ClientUsername":"-","DownstreamStatus":0,` +
		`"DownstreamContentSize":0,"Duration":3000000,"RequestMethod":"GET","RequestPath":"/clf",` +
		`"RequestProtocol":"HTTP/1.1","RequestCount":7,"RouterName":"r","ServiceURL":"http://192.0.2.20",` +
		`"StartUTC":"0001-01-01T00:00:00Z","OriginStatus":0,"RetryAttempts":0}`
	traefikOwn := `{"kind":"error","level":"error","msg":"boom"}`
	up <- "event: log\ndata: " + traefikOwn + "\n\nevent: log\ndata: " + common + "\n\nevent: cursor\ndata: {\"position\":500}\n\n"
	m := c.expect("log")
	rec := m["record"].(map[string]any)
	for k, v := range map[string]any{
		"format": "common", "timestamp": nil, "clientUsername": nil, "downstreamStatus": float64(0),
		"originStatus": nil, "retryAttempts": nil, "durationMs": float64(3), "clientAddr": nil,
	} {
		if rec[k] != v {
			t.Errorf("record.%s = %v, want %v", k, rec[k], v)
		}
	}
	if m["seq"] != float64(1) {
		t.Errorf("seq = %v; the Traefik error line must not count", m["seq"])
	}
	c.expect("checkpoint")
}

func TestStreamResumesAfterCursor(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)

	// Last-Event-ID wins over the query parameter.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	resp := h.get(ctx, "/api/v1/agents/"+testAgent+"/logs/stream?cursor=c1-agent-1-g1-o00000001",
		map[string]string{"Last-Event-ID": "c1-agent-1-g1-o00003000-s2"})
	_ = resp.Body.Close()
	cancel()
	agent.next(t)
	if got := agent.lastRequest().position; got != "3000" {
		t.Fatalf("agent position = %s, want 3000 from Last-Event-ID", got)
	}

	c := h.open(map[string]string{"Last-Event-ID": "c1-agent-1-g1-o00003000-s2"})
	up := agent.next(t)
	cp := c.expect("checkpoint")
	if cp["seq"] != float64(0) || cp["cursor"] != "c1-agent-1-g1-o00003000-s2" {
		t.Fatalf("opening checkpoint = %v", cp)
	}
	// The agent reads from 3000 again: records 4 and 5 were sent before.
	up <- legacyBatch(4, 5, 3500)
	up <- legacyBatch(6, 7, 4000)
	cp = c.expect("checkpoint")
	if cp["seq"] != float64(0) || cp["cursor"] != "c1-agent-1-g1-o00003500" {
		t.Fatalf("checkpoint after the skipped batch = %v", cp)
	}
	for n := 6; n <= 7; n++ {
		m := c.expect("log")
		if path(m) != streamcheck.RequestPath(n) || m["_id"] != fmt.Sprintf("c1-agent-1-g1-o00003500-s%d", n-5) {
			t.Fatalf("record %d: %v %v", n, path(m), m["_id"])
		}
	}
	c.close()

	h.open(map[string]string{"Last-Event-ID": ""})
	agent.next(t)
	if got := agent.lastRequest().position; got != "-1" {
		t.Errorf("empty Last-Event-ID: agent position = %s, want -1", got)
	}
}

func TestStreamRefusesBadCursors(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	for name, q := range map[string]string{
		"other agent":   "?cursor=c1-agent-2-g1-o00000010",
		"unknown gen":   "?cursor=c1-agent-1-g2-o00000010",
		"garbage":       "?cursor=hello",
		"zero skip":     "?cursor=c1-agent-1-g1-o10-s0",
		"no offset":     "?cursor=c1-agent-1-g1",
		"huge offset":   "?cursor=c1-agent-1-g1-o9999999999999999999",
		"letters":       "?cursor=c1-agent-1-g1-oABC",
		"bad agent id":  "?cursor=c1-_x-g1-o1",
		"no generation": "?cursor=c1-agent-1-o1",
	} {
		t.Run(name, func(t *testing.T) {
			resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream"+q, nil)
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"cursor_invalid"`) {
				t.Fatalf("status %d %s, want 400 cursor_invalid", resp.StatusCode, body)
			}
			if err := h.suite.ValidateError(body); err != nil {
				t.Error(err)
			}
		})
	}
	if n := agent.requestCount(); n != 0 {
		t.Errorf("the agent was called %d times", n)
	}
}

func TestStreamUnknownAgent(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	resp := h.get(t.Context(), "/api/v1/agents/agent-2/logs/stream", nil)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), `"not_found"`) {
		t.Fatalf("status %d %s, want 404 not_found", resp.StatusCode, body)
	}
	// Without credentials the answer is 401 whatever the agent ID, so a
	// caller cannot learn which agents exist.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, h.srv.URL+"/api/v1/agents/agent-2/logs/stream", nil)
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
}

func TestStreamAgentErrorsBeforeTheStream(t *testing.T) {
	checkNoGoroutineLeak(t)
	cases := []struct {
		agentStatus int
		status      int
		code        string
	}{
		{http.StatusUnauthorized, http.StatusBadGateway, "agent_unreachable"},
		{http.StatusForbidden, http.StatusBadGateway, "agent_unreachable"},
		{http.StatusNotFound, http.StatusBadGateway, "agent_incompatible"},
		{http.StatusServiceUnavailable, http.StatusServiceUnavailable, "unavailable"},
		{http.StatusTooManyRequests, http.StatusServiceUnavailable, "unavailable"},
		{http.StatusInternalServerError, http.StatusBadGateway, "agent_unreachable"},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.agentStatus), func(t *testing.T) {
			agent := newFakeAgent(t)
			agent.setStatus(tc.agentStatus)
			h := newHarness(t, agent.srv.URL)
			resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", nil)
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.status || !strings.Contains(string(body), `"`+tc.code+`"`) {
				t.Fatalf("status %d %s, want %d %s", resp.StatusCode, body, tc.status, tc.code)
			}
			if err := h.suite.ValidateError(body); err != nil {
				t.Error(err)
			}
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		h := newHarness(t, "http://"+addr)
		resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", nil)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), `"agent_unreachable"`) {
			t.Fatalf("status %d %s, want 502 agent_unreachable", resp.StatusCode, body)
		}
		if strings.Contains(h.logs.String(), "agent-secret") {
			t.Errorf("the agent token reached the log:\n%s", h.logs.String())
		}
	})
	t.Run("not an event stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{}")
		}))
		t.Cleanup(srv.Close)
		h := newHarness(t, srv.URL)
		resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", nil)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), `"agent_incompatible"`) {
			t.Fatalf("status %d %s, want 502 agent_incompatible", resp.StatusCode, body)
		}
	})
}

// TestStreamAgentRestart closes the agent mid-stream and starts it again on
// the same address: the open reader gets an error event and the connection
// ends; a new request streams again.
func TestStreamAgentRestart(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	addr := agent.srv.Listener.Addr().String()
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	up := agent.next(t)
	up <- legacyBatch(1, 1, 100)
	c.expect("log")
	c.expect("checkpoint")

	agent.close()
	if e := c.expect("error"); e["error"] != "agent_unreachable" {
		t.Errorf("error = %v", e)
	}
	c.expectEOF()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("the agent's port was taken before the restart: %v", err)
	}
	restarted := &fakeAgent{conns: make(chan chan string, 16)}
	restarted.srv = httptest.NewUnstartedServer(http.HandlerFunc(restarted.serve))
	_ = restarted.srv.Listener.Close()
	restarted.srv.Listener = ln
	restarted.srv.Start()
	t.Cleanup(restarted.close)

	c2 := h.open(nil)
	up2 := restarted.next(t)
	up2 <- legacyBatch(2, 2, 200)
	if m := c2.expect("log"); path(m) != streamcheck.RequestPath(2) || m["seq"] != float64(1) {
		t.Fatalf("after the restart got %v", m)
	}
}

func TestStreamAgentEndsCleanly(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	up := agent.next(t)
	close(up)
	e := c.expect("error")
	if e["error"] != "agent_unreachable" || !strings.Contains(e["message"].(string), "closed") {
		t.Errorf("error = %v", e)
	}
	c.expectEOF()
}

// TestStreamTimeout covers both time limits: the agent's own, which it
// announces with "event: end", and the dashboard's MaxDuration.
func TestStreamTimeout(t *testing.T) {
	checkNoGoroutineLeak(t)
	t.Run("agent limit", func(t *testing.T) {
		agent := newFakeAgent(t)
		h := newHarness(t, agent.srv.URL)
		c := h.open(nil)
		up := agent.next(t)
		up <- legacyBatch(1, 1, 100)
		c.expect("log")
		c.expect("checkpoint")
		up <- "event: end\ndata: stream timeout\n\n"
		e := c.expect("end")
		if e["reason"] != "timeout" || e["retryAfterMs"] != float64(1000) || e["resumeCursor"] != "c1-agent-1-g1-o00000100" {
			t.Errorf("end = %v", e)
		}
		c.expectEOF()
	})
	t.Run("dashboard limit", func(t *testing.T) {
		agent := newFakeAgent(t)
		h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) { o.MaxDuration = 200 * time.Millisecond })
		c := h.open(nil)
		agent.next(t)
		e := c.expect("end")
		if e["reason"] != "timeout" || e["resumeCursor"] != nil {
			t.Errorf("end = %v", e)
		}
		c.expectEOF()
	})
}

func TestStreamServerShutdown(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	agent.next(t)
	close(h.done)
	if e := c.expect("end"); e["reason"] != "server_shutdown" {
		t.Errorf("end = %v", e)
	}
	c.expectEOF()
}

func TestStreamPingsWhileIdle(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) { o.PingInterval = 50 * time.Millisecond })
	c := h.open(nil)
	agent.next(t)
	stop := time.AfterFunc(5*time.Second, c.close)
	defer stop.Stop()
	for pings := 0; pings < 2; {
		f, err := c.dec.Next()
		if err != nil {
			t.Fatalf("no pings: %v", err)
		}
		if f.IsComment() && f.Comment == "ping" {
			pings++
		}
	}
}

func TestStreamAgentIdleAndOversizedFrames(t *testing.T) {
	checkNoGoroutineLeak(t)
	t.Run("idle", func(t *testing.T) {
		silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		t.Cleanup(func() { silent.CloseClientConnections(); silent.Close() })
		h := newHarness(t, silent.URL, func(_ *Options, co *agentclient.Options) { co.IdleTimeout = 150 * time.Millisecond })
		c := h.open(nil)
		if e := c.expect("error"); e["error"] != "agent_unreachable" {
			t.Errorf("error = %v", e)
		}
		c.expectEOF()
	})
	t.Run("oversized", func(t *testing.T) {
		agent := newFakeAgent(t)
		h := newHarness(t, agent.srv.URL, func(_ *Options, co *agentclient.Options) { co.MaxFrameBytes = 1024 })
		c := h.open(nil)
		up := agent.next(t)
		up <- "event: log\ndata: " + strings.Repeat("x", 2048) + "\n\n"
		if e := c.expect("error"); e["error"] != "agent_incompatible" {
			t.Errorf("error = %v", e)
		}
		c.expectEOF()
	})
	t.Run("unreadable record", func(t *testing.T) {
		agent := newFakeAgent(t)
		h := newHarness(t, agent.srv.URL)
		c := h.open(nil)
		up := agent.next(t)
		up <- "event: log\ndata: {not json\n\n"
		if e := c.expect("error"); e["error"] != "agent_incompatible" {
			t.Errorf("error = %v", e)
		}
		c.expectEOF()
	})
}

// TestStreamOutlivesServerTimeouts runs a stream past short server read and
// write timeouts.
func TestStreamOutlivesServerTimeouts(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	srv := httptest.NewUnstartedServer(h.srv.Config.Handler)
	srv.Config.ReadTimeout = 100 * time.Millisecond
	srv.Config.WriteTimeout = 100 * time.Millisecond
	srv.Start()
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	h.srv = srv
	c := h.open(nil)
	up := agent.next(t)
	time.Sleep(400 * time.Millisecond)
	up <- legacyBatch(1, 1, 100)
	if m := c.expect("log"); path(m) != streamcheck.RequestPath(1) {
		t.Fatalf("got %v", m)
	}
}

func TestStreamLogNeverHoldsTokens(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	up := agent.next(t)
	up <- legacyBatch(1, 1, 100)
	c.expect("log")
	c.close()
	waitFor(t, "the stream record", func() bool { return strings.Contains(h.logs.String(), `"stream ended"`) })
	for _, secret := range []string{userToken, "agent-secret"} {
		if strings.Contains(h.logs.String(), secret) {
			t.Errorf("%q reached the log:\n%s", secret, h.logs.String())
		}
	}
	if !strings.Contains(h.logs.String(), `"principal":"tester"`) {
		t.Errorf("the stream record does not name the caller:\n%s", h.logs.String())
	}
}

// --- helpers ----------------------------------------------------------------

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// checkNoGoroutineLeak fails the test when, after its cleanups, more
// goroutines run than before it started. Register it first: cleanups run in
// reverse order, so it runs last.
func checkNoGoroutineLeak(t *testing.T) {
	t.Helper()
	before := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				t.Errorf("goroutine leak: %d before, %d after\n%s", before, runtime.NumGoroutine(), buf[:n])
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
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

package stream

import (
	"context"
	"encoding/json"
	"errors"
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
		return auth.Principal{ID: "tester", Role: "admin"}, nil
	}
	return auth.Principal{}, auth.ErrUnauthenticated
}

// --- fake v1 agent ----------------------------------------------------------

// fakeAgent speaks the agent's v1 stream: ": stream opened", then whatever
// the test sends on the request's channel, flushed as sent. Closing the
// channel ends the response.
type fakeAgent struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []agentRequest
	conns    chan chan string
	status   int    // when not 0, answer this status instead of a stream
	code     string // error code of that answer
	// refuseCursor answers 400 cursor_invalid to a request with a cursor.
	refuseCursor bool
}

type agentRequest struct {
	path   string
	resume string
	tail   string
	auth   string
}

func newFakeAgent(t *testing.T) *fakeAgent {
	t.Helper()
	a := &fakeAgent{conns: make(chan chan string, 16)}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.close)
	return a
}

func (a *fakeAgent) setStatus(code int, errCode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status, a.code = code, errCode
}

func (a *fakeAgent) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.requests = append(a.requests, agentRequest{path: r.URL.Path, resume: r.Header.Get("Last-Event-ID"),
		tail: r.URL.Query().Get("tail"), auth: r.Header.Get("X-Agent-Token")})
	status, code := a.status, a.code
	if a.refuseCursor && r.Header.Get("Last-Event-ID") != "" {
		status, code = http.StatusBadRequest, "cursor_invalid"
	}
	a.mu.Unlock()
	if r.URL.Path != "/api/v1/logs/stream" {
		http.NotFound(w, r)
		return
	}
	if status != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":%q,"message":"no","requestId":"agt-1"}`, code)
		return
	}
	// Queued before the answer goes out: the server may open its next stream
	// as soon as it has this one, and next hands them out in order.
	ch := make(chan string, 64)
	a.conns <- ch
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, ": stream opened\n\n")
	w.(http.Flusher).Flush()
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

// recordTemplate is a contract LogRecord with the request path and time to
// fill in.
const recordTemplate = `{"format":"json","timestamp":%q,"clientHost":"203.0.113.10","clientAddr":"203.0.113.10:51234",` +
	`"clientPort":51234,"clientUsername":null,"requestMethod":"GET","requestScheme":"https","requestProtocol":"HTTP/2.0",` +
	`"requestHost":"app.example.com","requestPort":443,"requestAddr":"app.example.com","requestPath":%q,` +
	`"downstreamStatus":200,"originStatus":200,"durationMs":12,"originDurationMs":10,"overheadMs":2,` +
	`"requestContentBytes":0,"originContentBytes":1532,"downstreamContentBytes":1532,"requestCount":41,` +
	`"retryAttempts":0,"entryPointName":"websecure","routerName":"app@docker","serviceName":"app@docker",` +
	`"serviceUrl":"http://192.0.2.20:8080","serviceAddr":"192.0.2.20:8080",` +
	`"headers":{"request":{"User-Agent":"fixture-client/1.0"},"origin":{},"downstream":{}}}`

func recordTime(n int) string {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Add(time.Duration(n) * time.Millisecond).Format("2006-01-02T15:04:05.000Z")
}

// agentLogData is the data of the agent's log event for line n, with the
// agent's own ID and the historical field the dashboard drops.
func agentLogData(n int) string {
	return fmt.Sprintf(`{"seq":%d,"agentId":"agt-remote","source":{"id":"src-1","path":"/var/log/traefik/access.log","generation":1},`+
		`"offset":%d,"historical":false,"record":`+recordTemplate+`}`, n, n*400, recordTime(n), streamcheck.RequestPath(n))
}

// agentBatch is what the agent writes for lines from through to: a log
// event each, then a checkpoint. The agent's cursor after line n is ac-n.
func agentBatch(from, to int) string {
	var b strings.Builder
	for n := from; n <= to; n++ {
		fmt.Fprintf(&b, "id: ac-%d\nevent: log\ndata: %s\n\n", n, agentLogData(n))
	}
	fmt.Fprintf(&b, "id: ac-%d\nevent: checkpoint\ndata: {\"seq\":%d,\"cursor\":\"ac-%d\",\"agentId\":\"agt-remote\",\"at\":\"2026-01-02T03:04:06.000Z\"}\n\n", to, to, to)
	return b.String()
}

// --- dashboard --------------------------------------------------------------

type harness struct {
	t        *testing.T
	srv      *httptest.Server
	handler  *Handler
	done     chan struct{}
	doneOnce sync.Once
	suite    *streamcheck.Suite
	logs     *syncBuffer
}

// shutdown closes Done, as the server does when it stops.
func (h *harness) shutdown() { h.doneOnce.Do(func() { close(h.done) }) }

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
		Hub:          HubOptions{Grace: 50 * time.Millisecond, MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond},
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
	h.handler = New(o)
	srv := httptest.NewServer(httpapi.NewHandler(httpapi.Options{Logger: o.Logger, MaxBodyBytes: 1 << 20, Stream: h.handler}))
	h.srv = srv
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		h.shutdown()
		h.handler.Hubs().Wait()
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
	return h.openPath("/api/v1/agents/"+testAgent+"/logs/stream", header)
}

func (h *harness) openPath(path string, header map[string]string) *client {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	resp := h.get(ctx, path, header)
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

// expectLog reads a log event and checks its record and seq.
func (c *client) expectLog(n int, seq int64) map[string]any {
	c.t.Helper()
	m := c.expect("log")
	if path(m) != streamcheck.RequestPath(n) || m["seq"] != float64(seq) || m["agentId"] != testAgent {
		c.t.Fatalf("got %v, want record %d as seq %d of %s", m, n, seq, testAgent)
	}
	return m
}

func TestStreamPassesLogsAndCheckpoints(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	if m := c.expect("checkpoint"); m["seq"] != float64(0) {
		t.Fatalf("first checkpoint = %v", m)
	}
	up := agent.next(t)
	if r := agent.lastRequest(); r.resume != "" || r.tail != "0" || r.auth != "agent-secret" {
		t.Errorf("agent request = %+v", r)
	}
	up <- agentBatch(1, 3)
	for n := 1; n <= 3; n++ {
		m := c.expectLog(n, int64(n))
		if _, ok := m["historical"]; ok {
			t.Error("the agent's historical field reached the client")
		}
	}
	if m := c.expect("checkpoint"); m["seq"] != float64(3) || m["cursor"] != m["_id"] {
		t.Errorf("checkpoint = %v", m)
	}
	// A gap from the agent goes on with this connection's afterSeq.
	up <- `event: gap` + "\ndata: " + `{"reason":"rotated","afterSeq":3,"source":{"id":"src-1","path":"/var/log/traefik/access.log","generation":1},"from":null,"to":null,"skippedBytes":10,"approxCount":null}` + "\n\n"
	if m := c.expect("gap"); m["reason"] != "rotated" || m["afterSeq"] != float64(3) || m["skippedBytes"] != float64(10) {
		t.Errorf("gap = %v", m)
	}
}

// TestSharedUpstreamOneConnection: ten readers of one agent share one agent
// request and each gets every record once, in order.
func TestSharedUpstreamOneConnection(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	clients := make([]*client, 10)
	for i := range clients {
		clients[i] = h.open(nil)
		clients[i].expect("checkpoint")
	}
	up := agent.next(t)
	for from := 1; from <= 100; from += 10 {
		up <- agentBatch(from, from+9)
	}
	for _, c := range clients {
		for n := 1; n <= 100; n++ {
			c.expectLog(n, int64(n))
			if n%10 == 0 {
				c.expect("checkpoint")
			}
		}
	}
	if n := agent.requestCount(); n != 1 {
		t.Fatalf("the agent got %d requests for 10 readers, want 1", n)
	}
	for _, c := range clients {
		c.close()
	}
	waitFor(t, "the hub to close after its grace period", func() bool { return len(h.handler.Hubs().Stats()) == 0 })
}

func TestResumeFromCursor(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) { o.Hub.Grace = time.Minute })
	a := h.open(nil)
	a.expect("checkpoint")
	up := agent.next(t)
	up <- agentBatch(1, 5)
	var third string
	for n := 1; n <= 5; n++ {
		if m := a.expectLog(n, int64(n)); n == 3 {
			third = m["_id"].(string)
		}
	}
	a.close()

	for name, header := range map[string]map[string]string{
		"Last-Event-ID": {"Last-Event-ID": third},
		"query":         nil,
	} {
		t.Run(name, func(t *testing.T) {
			var b *client
			if header == nil {
				b = h.openPath("/api/v1/agents/"+testAgent+"/logs/stream?cursor="+third, nil)
			} else {
				b = h.open(header)
			}
			b.expect("checkpoint")
			b.expectLog(4, 1)
			b.expectLog(5, 2)
			b.expect("checkpoint")
			b.close()
		})
	}
	if n := agent.requestCount(); n != 1 {
		t.Errorf("resuming opened %d agent requests, want 1", n)
	}
}

func TestCrossAgentCursorRejected(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	other := h.handler.Hubs().signer.encode(cursor{agentID: "agent-2", epoch: 1, seq: 1})
	for _, c := range []string{other, "c1-agent-1-g1-o00000000", "%%%"} {
		resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", map[string]string{"Last-Event-ID": c})
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"cursor_invalid"`) {
			t.Errorf("cursor %q: status %d %s, want 400 cursor_invalid", c, resp.StatusCode, body)
		}
		if err := h.suite.ValidateError(body); err != nil {
			t.Error(err)
		}
	}
	if n := agent.requestCount(); n != 0 {
		t.Errorf("the agent was called %d times before the cursor was checked", n)
	}
}

// TestExpiredCursorRestartsAtOldest: a cursor of an earlier process cannot
// resume; the client hears so and reads from the oldest record held.
func TestExpiredCursorRestartsAtOldest(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) { o.Hub.Grace = time.Minute })
	a := h.open(nil)
	a.expect("checkpoint")
	agent.next(t) <- agentBatch(1, 2)
	a.expectLog(1, 1)
	a.expectLog(2, 2)

	stale := newSigner().encode(cursor{agentID: testAgent, epoch: 1, seq: 1})
	b := h.open(map[string]string{"Last-Event-ID": stale})
	if e := b.expect("error"); e["error"] != "cursor_expired" {
		t.Fatalf("error = %v", e)
	}
	if g := b.expect("gap"); g["reason"] != "cursor_expired" || g["afterSeq"] != float64(0) {
		t.Fatalf("gap = %v", g)
	}
	b.expect("checkpoint")
	b.expectLog(1, 1)
	b.expectLog(2, 2)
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
			agent.setStatus(tc.agentStatus, "some_error")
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

// TestRetryStormAvoided: while the agent refuses, many readers share the
// hub's one attempt and its backoff rather than calling the agent each.
func TestRetryStormAvoided(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	agent.setStatus(http.StatusServiceUnavailable, "client_limit")
	h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) {
		o.Hub.MinBackoff, o.Hub.MaxBackoff, o.Hub.Grace = time.Minute, time.Minute, time.Minute
	})
	for range 20 {
		resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", nil)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status %d, want 503", resp.StatusCode)
		}
	}
	if n := agent.requestCount(); n != 1 {
		t.Errorf("20 refused readers made %d agent requests, want 1", n)
	}
}

// TestUpstreamReconnectResumes: when the agent stream ends, readers stay
// open and the hub reconnects from the last agent cursor.
func TestUpstreamReconnectResumes(t *testing.T) {
	checkNoGoroutineLeak(t)
	for name, stop := range map[string]func(chan string){
		"closed": func(up chan string) { close(up) },
		"agent end": func(up chan string) {
			up <- "event: end\ndata: {\"reason\":\"timeout\",\"retryAfterMs\":0,\"resumeCursor\":\"ac-2\"}\n\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			agent := newFakeAgent(t)
			h := newHarness(t, agent.srv.URL)
			c := h.open(nil)
			c.expect("checkpoint")
			up := agent.next(t)
			up <- agentBatch(1, 2)
			c.expectLog(1, 1)
			c.expectLog(2, 2)
			c.expect("checkpoint")
			stop(up)
			up2 := agent.next(t)
			if r := agent.lastRequest(); r.resume != "ac-2" {
				t.Errorf("reconnected with Last-Event-ID %q, want ac-2", r.resume)
			}
			up2 <- agentBatch(3, 3)
			c.expectLog(3, 3)
		})
	}
}

// TestAgentRestartReadersStay: the agent goes away and comes back on the
// same address; the reader stays open and carries on.
func TestAgentRestartReadersStay(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	addr := agent.srv.Listener.Addr().String()
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	c.expect("checkpoint")
	agent.next(t) <- agentBatch(1, 1)
	c.expectLog(1, 1)
	agent.close()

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
	up := restarted.next(t)
	if r := restarted.lastRequest(); r.resume != "ac-1" {
		t.Errorf("reconnected with Last-Event-ID %q, want ac-1", r.resume)
	}
	up <- agentBatch(2, 2)
	c.expect("checkpoint")
	c.expectLog(2, 2)
}

// TestAgentForgotCursor: the agent refuses the hub's cursor (its state was
// reset); the hub reconnects without one and readers get a gap.
func TestAgentForgotCursor(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	c.expect("checkpoint")
	up := agent.next(t)
	up <- agentBatch(1, 1)
	c.expectLog(1, 1)
	c.expect("checkpoint")
	agent.mu.Lock()
	agent.refuseCursor = true
	agent.mu.Unlock()
	close(up)
	up2 := agent.next(t)
	if r := agent.lastRequest(); r.resume != "" {
		t.Errorf("reconnected with Last-Event-ID %q, want none", r.resume)
	}
	if g := c.expect("gap"); g["reason"] != "cursor_expired" || g["afterSeq"] != float64(1) {
		t.Errorf("gap = %v", g)
	}
	up2 <- agentBatch(2, 2)
	c.expectLog(2, 2)
}

func TestStalledPeerTimeout(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL, func(_ *Options, co *agentclient.Options) { co.IdleTimeout = 200 * time.Millisecond })
	c := h.open(nil)
	c.expect("checkpoint")
	up := agent.next(t)
	up <- agentBatch(1, 1)
	c.expectLog(1, 1)
	c.expect("checkpoint")
	// The agent now sends nothing, not even a heartbeat.
	stalled := time.Now()
	up2 := agent.next(t)
	if waited := time.Since(stalled); waited < 150*time.Millisecond {
		t.Errorf("reconnected after %s, before the stall timeout", waited)
	}
	if r := agent.lastRequest(); r.resume != "ac-1" {
		t.Errorf("reconnected with Last-Event-ID %q, want ac-1", r.resume)
	}
	up2 <- agentBatch(2, 2)
	c.expectLog(2, 2)
}

func TestSplitFramesDecoded(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	c.expect("checkpoint")
	up := agent.next(t)
	batch := strings.ReplaceAll(agentBatch(1, 3), "\n", "\r\n")
	for i := 0; i < len(batch); i += 7 {
		up <- batch[i:min(i+7, len(batch))]
	}
	for n := 1; n <= 3; n++ {
		c.expectLog(n, int64(n))
	}
	c.expect("checkpoint")
}

func TestAgentRemovedEndsStreams(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	c.expect("checkpoint")
	agent.next(t) <- agentBatch(1, 1)
	c.expectLog(1, 1)
	c.expect("checkpoint")
	h.handler.Hubs().RemoveAgent(testAgent)
	if e := c.expect("error"); e["error"] != "not_found" {
		t.Errorf("error = %v", e)
	}
	c.expectEOF()
}

// A retired connection ends its streams with the reason, and opens no more.
func TestRetiredAgentEndsStreams(t *testing.T) {
	for _, c := range []struct {
		why        error
		code       string
		status     int
		refuseCode string
	}{
		{ErrAgentChanged, "unavailable", http.StatusServiceUnavailable, "unavailable"},
		{ErrAgentDisabled, "agent_disabled", http.StatusBadGateway, "agent_disabled"},
		{ErrAgentRemoved, "not_found", http.StatusNotFound, "not_found"},
	} {
		t.Run(c.code, func(t *testing.T) {
			checkNoGoroutineLeak(t)
			agent := newFakeAgent(t)
			h := newHarness(t, agent.srv.URL)
			s := h.open(nil)
			s.expect("checkpoint")
			agent.next(t)
			h.handler.Hubs().Retire(h.handler.o.Agent, c.why)
			if e := s.expect("error"); e["error"] != c.code {
				t.Errorf("error = %v", e)
			}
			s.expectEOF()
			w := httptest.NewRecorder()
			h.handler.writeUpstreamError(w, httptest.NewRequest(http.MethodGet, "/", nil), c.why)
			if w.Code != c.status || !strings.Contains(w.Body.String(), `"`+c.refuseCode+`"`) {
				t.Errorf("a new stream answers %d %s", w.Code, w.Body)
			}
			if _, err := h.handler.Hubs().Subscribe(context.Background(), h.handler.o.Agent, SubscribeOptions{}); err != c.why {
				t.Errorf("subscribe = %v, want %v", err, c.why)
			}
		})
	}
}

// A live reader that comes before ingestion waits for it, so the agent's
// stream opens at the stored position and nothing in between is skipped.
func TestLiveReaderWaitsForIngestion(t *testing.T) {
	checkNoGoroutineLeak(t)
	var mu sync.Mutex
	var resumes []string
	a := &Agent{ID: testAgent, open: func(ctx context.Context, resume string, _ int) (frameSource, error) {
		mu.Lock()
		resumes = append(resumes, resume)
		mu.Unlock()
		return nil, errors.New("synthetic: not reachable")
	}}
	done := make(chan struct{})
	hs := NewHubs(HubOptions{Done: done, MinBackoff: time.Minute})
	defer func() { close(done); hs.Wait() }()
	hs.AwaitDurable(a)
	reader := make(chan struct{})
	go func() {
		defer close(reader)
		_, _ = hs.Subscribe(context.Background(), a, SubscribeOptions{})
	}()
	select {
	case <-reader:
		t.Fatal("the reader did not wait")
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := hs.Subscribe(context.Background(), a, SubscribeOptions{Durable: true, AgentCursor: "stored"}); err != nil {
		t.Fatal(err)
	}
	<-reader
	mu.Lock()
	defer mu.Unlock()
	if len(resumes) != 1 || resumes[0] != "stored" {
		t.Errorf("the agent's stream was opened after %q, want only the stored position", resumes)
	}
}

func TestStreamTimeout(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL, func(o *Options, _ *agentclient.Options) { o.MaxDuration = 300 * time.Millisecond })
	c := h.open(nil)
	first := c.expect("checkpoint")
	agent.next(t)
	e := c.expect("end")
	if e["reason"] != "timeout" || e["retryAfterMs"] != float64(1000) || e["resumeCursor"] != first["_id"] {
		t.Errorf("end = %v", e)
	}
	c.expectEOF()
}

func TestStreamServerShutdown(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	c.expect("checkpoint")
	agent.next(t)
	h.shutdown()
	if e := c.expect("end"); e["reason"] != "server_shutdown" {
		t.Errorf("end = %v", e)
	}
	c.expectEOF()
	h.handler.Hubs().Wait()
	resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a stream after shutdown got %d, want 503", resp.StatusCode)
	}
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

// TestUnreadableAgentEventsEndStreams: what the agent sends but this
// dashboard cannot read will not get better by retrying, so open streams
// end with agent_incompatible.
func TestUnreadableAgentEventsEndStreams(t *testing.T) {
	checkNoGoroutineLeak(t)
	for name, tc := range map[string]struct {
		frame string
		opt   harnessOption
	}{
		"oversized": {"event: log\ndata: " + strings.Repeat("x", 2048) + "\n\n",
			func(_ *Options, co *agentclient.Options) { co.MaxFrameBytes = 1024 }},
		"unreadable record": {"event: log\ndata: {not json\n\n", nil},
		"unknown gap":       {"event: gap\ndata: {\"reason\":\"weather\"}\n\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			agent := newFakeAgent(t)
			var opts []harnessOption
			if tc.opt != nil {
				opts = append(opts, tc.opt)
			}
			h := newHarness(t, agent.srv.URL, opts...)
			c := h.open(nil)
			c.expect("checkpoint")
			agent.next(t) <- tc.frame
			if e := c.expect("error"); e["error"] != "agent_incompatible" {
				t.Errorf("error = %v", e)
			}
			c.expectEOF()
		})
	}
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
	c.expect("checkpoint")
	up := agent.next(t)
	time.Sleep(400 * time.Millisecond)
	up <- agentBatch(1, 1)
	c.expectLog(1, 1)
}

func TestStreamLogNeverHoldsTokens(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	h := newHarness(t, agent.srv.URL)
	c := h.open(nil)
	c.expect("checkpoint")
	agent.next(t) <- agentBatch(1, 1)
	c.expectLog(1, 1)
	c.close()
	waitFor(t, "the stream record", func() bool { return strings.Contains(h.logs.String(), `"stream ended"`) })
	for _, secret := range []string{userToken, "agent-secret", "/req-"} {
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

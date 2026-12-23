package delivery_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const installID = "0123456789abcdef0123456789abcdef"

// secretToken stands in for a webhook secret in every destination URL;
// it must never reach an attempt or a log line.
const secretToken = "SyntheticSecretToken0123456789abcdef"

var day = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

// each runs fn on SQLite and on PostgreSQL, each with new stores whose
// clock the test sets.
func each(t *testing.T, fn func(t *testing.T, e *env)) {
	for _, name := range []string{"sqlite", "postgres"} {
		t.Run(name, func(t *testing.T) {
			clock := &storetest.Clock{}
			clock.Set(day.Add(12 * time.Hour))
			e := &env{t: t, clock: clock, open: opener(t, name, clock), recv: newReceiver(t), prev: map[string]time.Time{}}
			e.st = e.open(t)
			a, err := e.st.Agents().Create(context.Background(), store.NewAgent{Name: "edge-01", URL: "http://edge-01.example.test:5000"})
			if err != nil {
				t.Fatal(err)
			}
			e.agent = a.ID
			fn(t, e)
		})
	}
}

func opener(t *testing.T, engine string, clock *storetest.Clock) func(*testing.T) store.Store {
	dir := t.TempDir()
	if engine == "sqlite" {
		return func(t *testing.T) store.Store {
			s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID, Now: clock.Now})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			return s
		}
	}
	schema, dsn := pgtest.Schema(t), pgtest.DSN(t)
	return func(t *testing.T) store.Store {
		s, err := postgres.Open(context.Background(), postgres.Options{URL: dsn, Schema: schema, Dir: dir,
			InstallID: installID, MaxConns: 8, StartupTimeout: 30 * time.Second, Now: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
}

type env struct {
	t     *testing.T
	clock *storetest.Clock
	open  func(*testing.T) store.Store
	st    store.Store
	recv  *receiver
	agent string
	prev  map[string]time.Time // last committed window per rule
}

// dest creates an enabled webhook destination that posts to the
// receiver's path name.
func (e *env) dest(name string) string {
	e.t.Helper()
	d, err := e.st.Destinations().Create(context.Background(), store.DestinationInput{Name: name,
		Type: store.DestinationWebhook, URL: e.recv.url(name), Enabled: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return d.ID
}

// rule creates a threshold rule on the env's agent with the destinations.
func (e *env) rule(dests ...string) store.Rule {
	e.t.Helper()
	th := 5.0
	in, err := store.NormalizeRule(store.RuleInput{Name: "synthetic rule", Enabled: true, AgentID: e.agent,
		DestinationIDs: dests, TriggerType: store.TriggerThreshold,
		Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: &th}}})
	if err != nil {
		e.t.Fatal(err)
	}
	r, err := e.st.AlertRules().Create(context.Background(), in)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// raise commits a breach of r for the window ending at end, as the
// scheduler does, with the outbox dispatcher.
func (e *env) raise(st store.Store, r store.Rule, end time.Time) store.AlertEvent {
	e.t.Helper()
	ev := store.AlertEvent{RuleID: r.ID, RuleName: r.Name, AgentID: e.agent, Kind: r.TriggerType,
		WindowStart: end.Add(-5 * time.Minute), WindowEnd: end, Complete: true, Payload: `{"synthetic":true}`}
	commit := store.AlertCommit{State: store.AlertState{RuleID: r.ID, AgentID: e.agent, Status: store.AlertBreached,
		Since: end, WindowEnd: end, FiredWindowEnd: end}, Prev: e.prev[r.ID], EvaluatedAt: e.clock.Now(), Triggered: true}
	err := st.AlertStates().Commit(context.Background(), commit, func(tx store.AlertTx) error {
		return dispatcher.Enqueue(context.Background(), tx, ev)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.prev[r.ID] = end
	return ev
}

// dispatcher is what raise enqueues with; the reproduce-first run swaps
// in the T13.1 EventLog.
var dispatcher interface {
	Enqueue(ctx context.Context, tx store.AlertTx, ev store.AlertEvent) error
} = delivery.Outbox{}

// worker returns a worker on st that sends webhooks over HTTP to the
// receiver, with a fixed jitter so delays are exact.
func (e *env) worker(st store.Store, owner string, idem bool) *delivery.Worker {
	return &delivery.Worker{Store: st, Owner: owner, Now: e.clock.Now, Logger: e.recv.logger,
		Senders: map[string]delivery.Sender{store.DestinationWebhook: httpSender{idem: idem}},
		Backoff: delivery.Backoff{Rand: func() float64 { return 1 }}}
}

func (e *env) step(w *delivery.Worker) int {
	e.t.Helper()
	n, err := w.Step(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) items(q store.OutboxQuery) []store.OutboxItem {
	e.t.Helper()
	its, err := e.st.Outbox().List(context.Background(), q)
	if err != nil {
		e.t.Fatal(err)
	}
	return its
}

// item returns the one item of a destination.
func (e *env) item(destID string) store.OutboxItem {
	e.t.Helper()
	var out []store.OutboxItem
	for _, it := range e.items(store.OutboxQuery{Limit: 1000}) {
		if it.DestinationID == destID {
			out = append(out, it)
		}
	}
	if len(out) != 1 {
		e.t.Fatalf("destination %s has %d items, want 1", destID, len(out))
	}
	return out[0]
}

func (e *env) attempts(itemID string) []store.DeliveryAttempt {
	e.t.Helper()
	as, err := e.st.Outbox().Attempts(context.Background(), itemID)
	if err != nil {
		e.t.Fatal(err)
	}
	return as
}

// httpSender posts the payload to the destination URL, like a generic
// webhook, and maps the status the way T13.3 proposes: 2xx success,
// 408, 429 and 5xx retryable, other 4xx permanent, no response retryable.
type httpSender struct{ idem bool }

func (s httpSender) IdempotentReceipt() bool { return s.idem }

func (s httpSender) Send(ctx context.Context, m delivery.Message) delivery.Result {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.Destination.URL, strings.NewReader(m.Event.Payload))
	if err != nil {
		return delivery.Result{Outcome: delivery.Permanent, Err: err}
	}
	req.Header.Set("Idempotency-Key", m.IdempotencyKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return delivery.Result{Outcome: delivery.Retryable, Err: err}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	c := resp.StatusCode
	switch {
	case c >= 200 && c < 300:
		return delivery.Result{Outcome: delivery.Success, StatusCode: c}
	case c == 408 || c == 429 || c >= 500:
		return delivery.Result{Outcome: delivery.Retryable, StatusCode: c, Err: fmt.Errorf("receiver answered %d", c)}
	}
	return delivery.Result{Outcome: delivery.Permanent, StatusCode: c, Err: fmt.Errorf("receiver answered %d", c)}
}

// receiver is a local HTTP server standing in for every destination. A
// path's script gives the statuses of its first requests (then 200); the
// status 0 drops the connection without an answer.
type receiver struct {
	srv    *httptest.Server
	logs   bytes.Buffer
	logger *slog.Logger

	mu       sync.Mutex
	script   map[string][]int
	reqs     []request
	inFlight map[string]int
	maxIn    map[string]int
	block    map[string]chan struct{}
	started  chan string
}

type request struct {
	path, key string
	status    int
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{script: map[string][]int{}, inFlight: map[string]int{}, maxIn: map[string]int{},
		block: map[string]chan struct{}{}, started: make(chan string, 64)}
	r.logger = slog.New(slog.NewTextHandler(&lockedWriter{w: &r.logs, mu: &r.mu}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	return r
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (r *receiver) url(name string) string {
	return r.srv.URL + "/" + name + "?token=" + secretToken
}

func (r *receiver) serve(w http.ResponseWriter, req *http.Request) {
	path := strings.TrimPrefix(req.URL.Path, "/")
	r.mu.Lock()
	r.inFlight[path]++
	r.maxIn[path] = max(r.maxIn[path], r.inFlight[path])
	status := 200
	if s := r.script[path]; len(s) > 0 {
		status, r.script[path] = s[0], s[1:]
	}
	block := r.block[path]
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.inFlight[path]--
		r.mu.Unlock()
	}()
	select {
	case r.started <- path:
	default:
	}
	if block != nil {
		select {
		case <-block:
		case <-req.Context().Done():
			return
		}
	}
	r.mu.Lock()
	r.reqs = append(r.reqs, request{path: path, key: req.Header.Get("Idempotency-Key"), status: status})
	r.mu.Unlock()
	if status == 0 {
		hj, ok := w.(http.Hijacker)
		if ok {
			if c, _, err := hj.Hijack(); err == nil {
				_ = c.Close()
				return
			}
		}
		status = 503
	}
	w.WriteHeader(status)
}

func (r *receiver) set(path string, statuses ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.script[path] = statuses
}

// count is how many requests path got; ok counts the 2xx answers.
func (r *receiver) count(path string) (all, ok int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, q := range r.reqs {
		if q.path == path {
			all++
			if q.status >= 200 && q.status < 300 {
				ok++
			}
		}
	}
	return all, ok
}

func (r *receiver) requests() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]request(nil), r.reqs...)
}

func (r *receiver) logText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logs.String()
}

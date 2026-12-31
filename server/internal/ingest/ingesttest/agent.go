// Package ingesttest gives the ingest tests and the crash-test binary a
// synthetic v1 agent and a counting sink. Only tests and the crash-test
// helper import it; its records are numbered, never real logs.
package ingesttest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// SourceID and SourcePath name the one log file the synthetic agent follows.
const (
	SourceID   = "src-00112233445566aa"
	SourcePath = "/logs/access.log"
	recordSize = 100 // bytes between two records' offsets
)

// Agent serves the agent's v1 log stream from numbered records 1..Total of
// one source. Record n has offset n*100 and the field "n". A cursor is
// "c:<epoch>:<n>": resuming after it sends record n-Overlap+1 onwards, so
// every resume replays Overlap records the reader already had, as a real
// agent may after a crash. A cursor from another epoch is answered 400, as
// an agent whose state was reset answers, or after Expire with an open
// stream and a cursor_expired gap. Without a cursor the agent of the
// first epoch sends every record, and a later one starts at its live end, as
// a real agent does.
type Agent struct {
	srv *httptest.Server

	mu         sync.Mutex
	total      int
	generation int64
	epoch      int
	overlap    int
	chunk      int
	pace       time.Duration
	opens      int
	expired    bool // cursors of earlier epochs are expired, not refused
	changed    chan struct{}
}

// AgentOptions configure NewAgent.
type AgentOptions struct {
	// Total is how many records exist when the agent starts.
	Total int
	// Overlap is how many already-delivered records a resume replays.
	Overlap int
	// Chunk is how many records go out between checkpoints (default 100);
	// Pace is the pause after each chunk.
	Chunk int
	Pace  time.Duration
}

// NewAgent starts the synthetic agent. Close it when done.
func NewAgent(o AgentOptions) *Agent {
	if o.Chunk <= 0 {
		o.Chunk = 100
	}
	a := &Agent{total: o.Total, generation: 1, epoch: 1, overlap: o.Overlap, chunk: o.Chunk,
		pace: o.Pace, changed: make(chan struct{})}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	return a
}

// Close stops the server and ends open streams.
func (a *Agent) Close() {
	a.srv.CloseClientConnections()
	a.srv.Close()
}

// URL is the agent's base URL.
func (a *Agent) URL() string { return a.srv.URL }

// StreamAgent returns the hub's view of this agent under id.
func (a *Agent) StreamAgent(id string) (*stream.Agent, error) {
	c, err := agentclient.New(a.srv.URL, "", agentclient.Options{ConnectTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	return &stream.Agent{ID: id, Client: c}, nil
}

// Append adds n records and wakes open streams.
func (a *Agent) Append(n int) {
	a.mu.Lock()
	a.total += n
	a.wake()
	a.mu.Unlock()
}

// Reset forgets every cursor the agent issued, as an agent whose state
// directory was replaced does.
func (a *Agent) Reset() {
	a.mu.Lock()
	a.epoch++
	a.wake()
	a.mu.Unlock()
}

// Expire keeps the agent's cursors but loses the place they name, as when
// its log was moved to another machine: a resume opens the stream with a
// cursor_expired gap at the live end, and generations count from 1 again.
func (a *Agent) Expire() {
	a.mu.Lock()
	a.epoch++
	a.expired = true
	a.generation = 1
	a.wake()
	a.mu.Unlock()
}

// SetGeneration numbers the records from here on with generation g.
func (a *Agent) SetGeneration(g int64) {
	a.mu.Lock()
	a.generation = g
	a.mu.Unlock()
}

// Opens counts stream requests.
func (a *Agent) Opens() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.opens
}

// Total is how many records exist.
func (a *Agent) Total() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.total
}

func (a *Agent) wake() {
	close(a.changed)
	a.changed = make(chan struct{})
}

func (a *Agent) cursor(n int) string { return "c:" + strconv.Itoa(a.epoch) + ":" + strconv.Itoa(n) }

// after parses a cursor; ok is false when this agent did not issue it.
func (a *Agent) after(c string) (int, bool) {
	parts := strings.Split(c, ":")
	if len(parts) != 3 || parts[0] != "c" || parts[1] != strconv.Itoa(a.epoch) {
		return 0, false
	}
	n, err := strconv.Atoi(parts[2])
	return n, err == nil && n >= 0
}

func (a *Agent) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/logs/stream" {
		http.NotFound(w, r)
		return
	}
	a.mu.Lock()
	a.opens++
	next := 1
	expired := false
	if c := r.Header.Get("Last-Event-ID"); c != "" {
		n, ok := a.after(c)
		expired = !ok && a.expired
		if !ok && !expired {
			a.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"cursor_invalid","message":"not a cursor of this agent"}`))
			return
		}
		next = max(1, n+1-a.overlap)
		if expired {
			next = a.total + 1
		}
	} else if a.epoch > 1 {
		next = a.total + 1
	}
	epoch := a.epoch
	a.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	seq := int64(0)
	send := func(event, id string, body map[string]any) error {
		seq++
		body["seq"] = seq
		body["agentId"] = "synthetic"
		data, _ := json.Marshal(body)
		var b strings.Builder
		if id != "" {
			b.WriteString("id: " + id + "\n")
		}
		b.WriteString("event: " + event + "\ndata: ")
		b.Write(data)
		b.WriteString("\n\n")
		if _, err := w.Write([]byte(b.String())); err != nil {
			return err
		}
		if fl != nil {
			fl.Flush()
		}
		return nil
	}
	if expired {
		if send("error", "", map[string]any{"error": "cursor_expired"}) != nil ||
			send("gap", "", map[string]any{"reason": "cursor_expired"}) != nil {
			return
		}
	}
	a.mu.Lock()
	first := a.cursor(next - 1)
	a.mu.Unlock()
	if err := send("checkpoint", first, map[string]any{"cursor": first}); err != nil {
		return
	}
	for {
		a.mu.Lock()
		total, gen, changed, cur := a.total, a.generation, a.changed, a.epoch
		a.mu.Unlock()
		if cur != epoch {
			return // reset: the client reconnects and is refused
		}
		if next > total {
			select {
			case <-r.Context().Done():
				return
			case <-changed:
				continue
			case <-time.After(5 * time.Second):
				if _, err := w.Write([]byte(": ping\n\n")); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
				continue
			}
		}
		end := min(total, next+a.chunk-1)
		for n := next; n <= end; n++ {
			id := a.cursor(n)
			rec := map[string]any{"n": n, "timestamp": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Millisecond).Format(time.RFC3339Nano)}
			body := map[string]any{"source": map[string]any{"id": SourceID, "path": SourcePath, "generation": gen},
				"offset": int64(n) * recordSize, "historical": false, "record": rec}
			if err := send("log", id, body); err != nil {
				return
			}
		}
		next = end + 1
		if err := send("checkpoint", a.cursor(end), map[string]any{"cursor": a.cursor(end)}); err != nil {
			return
		}
		if a.pace > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(a.pace):
			}
		}
	}
}

// RecordNumber reads the "n" field of a synthetic record.
func RecordNumber(rec json.RawMessage) (int, error) {
	var v struct {
		N *int `json:"n"`
	}
	if err := json.Unmarshal(rec, &v); err != nil || v.N == nil {
		return 0, fmt.Errorf("not a synthetic record: %s", rec)
	}
	return *v.N, nil
}

// WaitFor polls cond until it holds or the timeout passes.
func WaitFor(ctx context.Context, timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return cond()
}

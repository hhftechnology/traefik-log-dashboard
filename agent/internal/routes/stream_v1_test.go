package routes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// jsonAccessLine is one Traefik JSON access line for request n.
func jsonAccessLine(n, status int) string {
	return fmt.Sprintf(`{"ClientAddr":"192.0.2.1:41234","ClientHost":"192.0.2.1","RequestMethod":"GET","RequestHost":"app.example.com","RequestPath":"/p%06d","StartUTC":"2026-01-02T03:04:05.123Z","DownstreamStatus":%d,"Duration":1500000,"RequestCount":%d}`, n, status, n)
}

// appendLines appends requests from..to, each in one write.
func appendLines(t *testing.T, path string, from, to, status int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for i := from; i <= to; i++ {
		if _, err := f.WriteString(jsonAccessLine(i, status) + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

func streamConfig(path string) *config.Config {
	return &config.Config{
		AccessPath:             path,
		StreamBatchLines:       100,
		StreamFlushIntervalMS:  10,
		StreamMaxClients:       5,
		StreamMaxDurationSec:   30,
		StreamMaxBytesPerBatch: 64 * 1024,
		FollowPollInterval:     10 * time.Millisecond,
		FollowDrainTimeout:     200 * time.Millisecond,
		HistoryTailRecords:     logs.DefaultHistoryTailRecords,
	}
}

type streamServer struct {
	*httptest.Server
	h          *Handler
	cancelBase context.CancelFunc
}

func newStreamServer(t *testing.T, cfg *config.Config, sm *state.StateManager) *streamServer {
	t.Helper()
	if sm == nil {
		sm = state.NewStateManager(cfg)
	}
	h := NewHandler(cfg, sm)
	h.heartbeat = 50 * time.Millisecond
	base, cancel := context.WithCancel(context.Background())
	h.SetBaseContext(base)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(h.HandleStreamLogs))
	srv.Config.BaseContext = func(net.Listener) context.Context { return base }
	srv.Start()
	t.Cleanup(func() { cancel(); srv.Close() })
	return &streamServer{Server: srv, h: h, cancelBase: cancel}
}

type frame struct {
	Event, ID, Data string
	HasID           bool
	Comment         string
}

// sseClient reads one stream and keeps every frame and comment.
type sseClient struct {
	t      *testing.T
	resp   *http.Response
	cancel context.CancelFunc
	frames chan frame
	reqID  string
	seen   []frame // every frame and comment, for the shape check
	mu     sync.Mutex
}

func openStream(t *testing.T, srv *streamServer, query url.Values, lastEventID string) *sseClient {
	t.Helper()
	resp, cl := tryOpen(t, srv, query, lastEventID)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream answered %d: %s", resp.StatusCode, body)
	}
	return cl
}

func tryOpen(t *testing.T, srv *streamServer, query url.Values, lastEventID string) (*http.Response, *sseClient) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/logs/stream?"+query.Encode(), nil)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cl := &sseClient{t: t, resp: resp, cancel: cancel, frames: make(chan frame, 100000), reqID: resp.Header.Get("X-Request-Id")}
	t.Cleanup(cl.close)
	if resp.StatusCode == http.StatusOK {
		go cl.read()
	}
	return resp, cl
}

func (c *sseClient) close() {
	c.cancel()
	_ = c.resp.Body.Close()
}

func (c *sseClient) read() {
	defer close(c.frames)
	br := bufio.NewReader(c.resp.Body)
	var f frame
	hasData := false
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "":
			if hasData {
				c.frames <- f
			}
			f, hasData = frame{}, false
		case strings.HasPrefix(line, ":"):
			c.frames <- frame{Comment: strings.TrimSpace(line[1:])}
		case strings.HasPrefix(line, "id: "):
			f.ID, f.HasID = line[4:], true
		case strings.HasPrefix(line, "event: "):
			f.Event = line[7:]
		case strings.HasPrefix(line, "data: "):
			f.Data, hasData = line[6:], true
		}
	}
}

// next returns the next event frame, skipping comments.
func (c *sseClient) next(timeout time.Duration) (frame, bool) {
	deadline := time.After(timeout)
	for {
		select {
		case f, ok := <-c.frames:
			if !ok {
				return frame{}, false
			}
			c.mu.Lock()
			c.seen = append(c.seen, f)
			c.mu.Unlock()
			if f.Comment != "" {
				continue
			}
			return f, true
		case <-deadline:
			return frame{}, false
		}
	}
}

// until collects event frames until stop returns true for one of them.
func (c *sseClient) until(stop func(frame) bool, timeout time.Duration) []frame {
	c.t.Helper()
	var out []frame
	deadline := time.Now().Add(timeout)
	for {
		f, ok := c.next(time.Until(deadline))
		if !ok {
			c.t.Fatalf("stream ended or timed out after %d frames; last %+v", len(out), last(out))
		}
		out = append(out, f)
		if stop(f) {
			return out
		}
	}
}

func last(fs []frame) frame {
	if len(fs) == 0 {
		return frame{}
	}
	return fs[len(fs)-1]
}

type gotLog struct {
	Seq        int64
	Path       string // record's request path
	Status     int
	Offset     int64
	Generation int64
	Historical bool
	ID         string
}

func logsOf(t *testing.T, fs []frame) []gotLog {
	t.Helper()
	var out []gotLog
	for _, f := range fs {
		if f.Event != "log" {
			continue
		}
		var ev struct {
			Seq        int64 `json:"seq"`
			Offset     int64 `json:"offset"`
			Historical bool  `json:"historical"`
			Source     struct {
				Generation int64 `json:"generation"`
			} `json:"source"`
			Record struct {
				RequestPath      string `json:"requestPath"`
				DownstreamStatus int    `json:"downstreamStatus"`
			} `json:"record"`
		}
		if err := json.Unmarshal([]byte(f.Data), &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, gotLog{ev.Seq, ev.Record.RequestPath, ev.Record.DownstreamStatus, ev.Offset, ev.Source.Generation, ev.Historical, f.ID})
	}
	return out
}

func isCheckpoint(f frame) bool { return f.Event == "checkpoint" }

func hasPath(p string) func(frame) bool {
	return func(f frame) bool { return f.Event == "log" && strings.Contains(f.Data, `"requestPath":"`+p+`"`) }
}

var (
	cursorRe    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	timestampRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)
	idRe        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	requestIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

var eventKeys = map[string][]string{
	"log":        {"agentId", "historical", "offset", "record", "seq", "source"},
	"checkpoint": {"agentId", "at", "cursor", "seq"},
	"gap":        {"afterSeq", "approxCount", "from", "reason", "skippedBytes", "source", "to"},
	"end":        {"reason", "resumeCursor", "retryAfterMs"},
	"error":      {"error", "message", "requestId"},
}

var recordKeys = []string{"clientAddr", "clientHost", "clientPort", "clientUsername", "downstreamContentBytes",
	"downstreamStatus", "durationMs", "entryPointName", "format", "headers", "originContentBytes", "originDurationMs",
	"originStatus", "overheadMs", "requestAddr", "requestContentBytes", "requestCount", "requestHost", "requestMethod",
	"requestPath", "requestPort", "requestProtocol", "requestScheme", "retryAttempts", "routerName", "serviceAddr",
	"serviceName", "serviceUrl", "timestamp"}

func keysOf(m map[string]any) []string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// checkShapes checks every frame against the T06.3 event shapes (the log
// event also has historical) and the stream rules of api/README.md: seq
// goes up by one, checkpoint and gap carry the last seq, offsets move
// forward per source, only log and checkpoint frames have an id, nothing
// follows end, and an error carries the request ID.
func (c *sseClient) checkShapes() {
	t := c.t
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	var lastSeq int64
	offsets := map[string]int64{}
	ended := false
	for _, f := range c.seen {
		if f.Comment != "" {
			continue
		}
		if ended {
			t.Fatalf("frame after end: %+v", f)
		}
		want, ok := eventKeys[f.Event]
		if !ok {
			t.Fatalf("unknown event %q", f.Event)
		}
		var m map[string]any
		dec := json.NewDecoder(strings.NewReader(f.Data))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("%s data is not one JSON object: %v", f.Event, err)
		}
		if got := keysOf(m); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s keys %v, want %v", f.Event, got, want)
		}
		if (f.Event == "log" || f.Event == "checkpoint") != f.HasID {
			t.Fatalf("%s frame id presence %v", f.Event, f.HasID)
		}
		if f.HasID && (!cursorRe.MatchString(f.ID) || len(f.ID) > 1024) {
			t.Fatalf("id %q is not a cursor", f.ID)
		}
		num := func(k string) int64 {
			n, err := m[k].(json.Number).Int64()
			if err != nil {
				t.Fatalf("%s.%s is not an integer: %v", f.Event, k, m[k])
			}
			return n
		}
		switch f.Event {
		case "log":
			seq := num("seq")
			if seq != lastSeq+1 {
				t.Fatalf("seq %d follows %d", seq, lastSeq)
			}
			lastSeq = seq
			if !idRe.MatchString(m["agentId"].(string)) {
				t.Fatalf("agentId %v", m["agentId"])
			}
			src := m["source"].(map[string]any)
			if fmt.Sprint(keysOf(src)) != "[generation id path]" {
				t.Fatalf("source keys %v", keysOf(src))
			}
			gen, _ := src["generation"].(json.Number).Int64()
			if gen < 1 {
				t.Fatalf("generation %d", gen)
			}
			key := fmt.Sprintf("%v/%d", src["id"], gen)
			off := num("offset")
			if prev, ok := offsets[key]; ok && off <= prev {
				t.Fatalf("offset %d does not move past %d in %s", off, prev, key)
			}
			offsets[key] = off
			if _, ok := m["historical"].(bool); !ok {
				t.Fatalf("historical is not a boolean")
			}
			rec := m["record"].(map[string]any)
			if got := keysOf(rec); fmt.Sprint(got) != fmt.Sprint(recordKeys) {
				t.Fatalf("record keys %v", got)
			}
			if ts, ok := rec["timestamp"].(string); ok && !timestampRe.MatchString(ts) {
				t.Fatalf("timestamp %q", ts)
			}
		case "checkpoint":
			if m["cursor"] != f.ID {
				t.Fatalf("checkpoint cursor differs from its id")
			}
			if num("seq") != lastSeq {
				t.Fatalf("checkpoint seq %d, last log seq %d", num("seq"), lastSeq)
			}
			if !timestampRe.MatchString(m["at"].(string)) {
				t.Fatalf("at %v", m["at"])
			}
		case "gap":
			if num("afterSeq") != lastSeq {
				t.Fatalf("gap afterSeq %d, last log seq %d", num("afterSeq"), lastSeq)
			}
			switch m["reason"] {
			case "rotated", "truncated", "source_missing", "buffer_overflow", "cursor_expired":
			default:
				t.Fatalf("gap reason %v", m["reason"])
			}
		case "end":
			ended = true
			switch m["reason"] {
			case "timeout", "server_shutdown", "revoked", "client_limit":
			default:
				t.Fatalf("end reason %v", m["reason"])
			}
			if rc, ok := m["resumeCursor"].(string); ok && (!cursorRe.MatchString(rc) || len(rc) > 1024) {
				t.Fatalf("resumeCursor %q", rc)
			}
		case "error":
			if m["requestId"] != c.reqID || !requestIDRe.MatchString(c.reqID) {
				t.Fatalf("error requestId %v, header %q", m["requestId"], c.reqID)
			}
		}
	}
}

func q(kv ...string) url.Values {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func reqPath(n int) string { return fmt.Sprintf("/p%06d", n) }

// TestHistoricalTailBoundary (#198): with tails of 0, 10, 5,000 and more
// than the file holds, the stream sends that many of the newest records as
// historical, oldest first, then the records appended after it attached as
// live, each exactly once.
func TestHistoricalTailBoundary(t *testing.T) {
	const existing = 6000
	for _, tail := range []int{0, 10, 5000, 10000} {
		t.Run(fmt.Sprintf("tail=%d", tail), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "access.log")
			appendLines(t, path, 1, existing, 200)
			srv := newStreamServer(t, streamConfig(path), nil)
			cl := openStream(t, srv, q("tail", fmt.Sprint(tail)), "")
			first := cl.until(isCheckpoint, 20*time.Second)
			appendLines(t, path, existing+1, existing+5, 200)
			rest := cl.until(hasPath(reqPath(existing+5)), 10*time.Second)
			got := logsOf(t, append(first, rest...))

			wantHist := min(tail, existing)
			if len(got) != wantHist+5 {
				t.Fatalf("%d records, want %d historical + 5 live", len(got), wantHist)
			}
			for i, g := range got {
				n := existing - wantHist + 1 + i
				if g.Path != reqPath(n) {
					t.Fatalf("record %d is %s, want %s", i, g.Path, reqPath(n))
				}
				if g.Historical != (n <= existing) {
					t.Fatalf("%s historical=%v", g.Path, g.Historical)
				}
			}
			cl.checkShapes()
		})
	}
}

// TestHistoricalFlagged: tail records are historical and share the cursor
// of the live boundary, so a reconnect mid-tail never replays them as live.
func TestHistoricalFlagged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 20, 200)
	srv := newStreamServer(t, streamConfig(path), nil)
	cl := openStream(t, srv, q("tail", "5"), "")
	fs := cl.until(isCheckpoint, 5*time.Second)
	cp := last(fs)
	got := logsOf(t, fs)
	if len(got) != 5 {
		t.Fatalf("%d historical records, want 5", len(got))
	}
	for _, g := range got {
		if !g.Historical || g.ID != cp.ID {
			t.Fatalf("%s: historical=%v, id equal to the boundary checkpoint: %v", g.Path, g.Historical, g.ID == cp.ID)
		}
	}
	appendLines(t, path, 21, 21, 200)
	live := logsOf(t, cl.until(hasPath(reqPath(21)), 5*time.Second))
	if len(live) != 1 || live[0].Historical || live[0].ID == cp.ID {
		t.Fatalf("live record %+v", live)
	}
	cl.checkShapes()
}

// TestNoDuplicateAtJoin attaches while lines are being written: every line
// arrives exactly once, historical ones first, with no gap between the tail
// and the live part.
func TestNoDuplicateAtJoin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 500, 200)
	const total = 900
	srv := newStreamServer(t, streamConfig(path), nil)

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := 501; i <= total; i++ {
			_, _ = f.WriteString(jsonAccessLine(i, 200) + "\n")
			if i%20 == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	time.Sleep(2 * time.Millisecond)
	cl := openStream(t, srv, q("tail", "100"), "")
	fs := cl.until(hasPath(reqPath(total)), 20*time.Second)
	<-writerDone
	got := logsOf(t, fs)
	if len(got) == 0 {
		t.Fatal("no records")
	}
	var firstN int
	if _, err := fmt.Sscanf(got[0].Path, "/p%d", &firstN); err != nil {
		t.Fatal(err)
	}
	if len(got) != total-firstN+1 {
		t.Fatalf("%d records from %s to %s: duplicates or holes", len(got), got[0].Path, reqPath(total))
	}
	live := false
	for i, g := range got {
		if g.Path != reqPath(firstN+i) {
			t.Fatalf("record %d is %s, want %s", i, g.Path, reqPath(firstN+i))
		}
		if !g.Historical {
			live = true
		} else if live {
			t.Fatalf("historical %s after a live record", g.Path)
		}
	}
	cl.checkShapes()
}

// TestOldErrorBurstHistorical: a burst of 5xx records that is only in the
// tail is flagged historical, so nothing notifies on it.
func TestOldErrorBurstHistorical(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 40, 503)
	srv := newStreamServer(t, streamConfig(path), nil)
	cl := openStream(t, srv, q("tail", "100"), "")
	fs := cl.until(isCheckpoint, 5*time.Second)
	appendLines(t, path, 41, 45, 200)
	fs = append(fs, cl.until(hasPath(reqPath(45)), 5*time.Second)...)
	errs := 0
	for _, g := range logsOf(t, fs) {
		if g.Status >= 500 {
			errs++
			if !g.Historical {
				t.Fatalf("old error %s sent as live", g.Path)
			}
		} else if g.Historical {
			t.Fatalf("new record %s sent as historical", g.Path)
		}
	}
	if errs != 40 {
		t.Fatalf("%d old errors, want 40", errs)
	}
	cl.checkShapes()
}

func TestTailEmptyAndRotatedFile(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "access.log")
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		srv := newStreamServer(t, streamConfig(path), nil)
		cl := openStream(t, srv, nil, "")
		fs := cl.until(isCheckpoint, 5*time.Second)
		if len(fs) != 1 || !strings.Contains(fs[0].Data, `"seq":0`) {
			t.Fatalf("frames before the first checkpoint: %+v", fs)
		}
		appendLines(t, path, 1, 2, 200)
		got := logsOf(t, cl.until(hasPath(reqPath(2)), 5*time.Second))
		if len(got) != 2 || got[0].Historical || got[0].Offset != 0 {
			t.Fatalf("live records %+v", got)
		}
		cl.checkShapes()
	})
	t.Run("rotated", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "access.log")
		appendLines(t, path, 1, 20, 200)
		srv := newStreamServer(t, streamConfig(path), nil)
		cl := openStream(t, srv, q("tail", "5"), "")
		fs := cl.until(isCheckpoint, 5*time.Second)
		appendLines(t, path, 21, 22, 200) // written to the old file before rotation
		if err := os.Rename(path, path+".1"); err != nil {
			t.Fatal(err)
		}
		appendLines(t, path, 23, 25, 200) // the new file
		fs = append(fs, cl.until(hasPath(reqPath(25)), 10*time.Second)...)
		got := logsOf(t, fs)
		var paths []string
		for _, g := range got {
			paths = append(paths, g.Path)
		}
		want := []string{}
		for n := 16; n <= 25; n++ {
			want = append(want, reqPath(n))
		}
		if fmt.Sprint(paths) != fmt.Sprint(want) {
			t.Fatalf("records %v, want %v", paths, want)
		}
		for _, g := range got {
			wantGen := int64(1)
			if g.Path >= reqPath(23) {
				wantGen = 2
			}
			if g.Generation != wantGen || g.Historical != (g.Path <= reqPath(20)) {
				t.Fatalf("%s: generation %d historical %v", g.Path, g.Generation, g.Historical)
			}
		}
		cl.checkShapes()
	})
}

// TestStreamCursorBoundToSource: a cursor resumes only on the agent and the
// files it was issued for.
func TestStreamCursorBoundToSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "access.log")
	appendLines(t, path, 1, 10, 200)
	srv := newStreamServer(t, streamConfig(path), nil)
	srv.h.SetStreamIdentity("agent-a", bytes.Repeat([]byte{1}, cursorKeyLen))
	cl := openStream(t, srv, q("tail", "2"), "")
	cp := last(cl.until(isCheckpoint, 5*time.Second))
	cl.close()

	refused := func(t *testing.T, s *streamServer, cursor string) {
		t.Helper()
		resp, _ := tryOpen(t, s, q("cursor", cursor), "")
		var body errorBodyV1
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if resp.StatusCode != http.StatusBadRequest || body.Error != "cursor_invalid" || body.RequestID != resp.Header.Get("X-Request-Id") {
			t.Fatalf("answer %d %+v", resp.StatusCode, body)
		}
	}
	t.Run("other agent", func(t *testing.T) {
		other := newStreamServer(t, streamConfig(path), nil)
		other.h.SetStreamIdentity("agent-b", bytes.Repeat([]byte{2}, cursorKeyLen))
		refused(t, other, cp.ID)
	})
	t.Run("other source", func(t *testing.T) {
		otherPath := filepath.Join(dir, "other.log")
		appendLines(t, otherPath, 1, 1, 200)
		w, err := logs.PlanTail(otherPath, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		c := srv.h.streamSigner().encode(streamCursor{IssuedAt: time.Now(),
			Positions: []cursorPos{{ID: sourceID(otherPath), Source: w.Source, Offset: w.Boundary}}})
		refused(t, srv, c)
	})
	t.Run("changed", func(t *testing.T) {
		b := []byte(cp.ID)
		b[len(b)/2] ^= 1
		refused(t, srv, string(b))
		refused(t, srv, "not-a-cursor")
	})
	t.Run("resumes", func(t *testing.T) {
		appendLines(t, path, 11, 12, 200)
		cl := openStream(t, srv, nil, cp.ID)
		fs := cl.until(hasPath(reqPath(12)), 5*time.Second)
		got := logsOf(t, fs)
		if len(got) != 2 || got[0].Path != reqPath(11) || got[0].Historical || got[0].Seq != 1 {
			t.Fatalf("resumed records %+v", got)
		}
		if fs[0].Event != "checkpoint" || !strings.Contains(fs[0].Data, `"seq":0`) {
			t.Fatalf("a resumed stream opens with a checkpoint, got %+v", fs[0])
		}
		cl.checkShapes()
	})
	t.Run("expired", func(t *testing.T) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		appendLines(t, path, 100, 102, 200)
		cl := openStream(t, srv, q("tail", "2"), cp.ID)
		fs := cl.until(isCheckpoint, 5*time.Second)
		if fs[0].Event != "error" || !strings.Contains(fs[0].Data, `"cursor_expired"`) ||
			fs[1].Event != "gap" || !strings.Contains(fs[1].Data, `"reason":"cursor_expired"`) {
			t.Fatalf("expired cursor frames %+v", fs[:2])
		}
		got := logsOf(t, fs)
		if len(got) != 2 || got[0].Path != reqPath(101) || !got[0].Historical {
			t.Fatalf("tail after expiry %+v", got)
		}
		cl.checkShapes()
	})
}

func endOf(t *testing.T, f frame) endEventV1 {
	t.Helper()
	var ev endEventV1
	if f.Event != "end" || json.Unmarshal([]byte(f.Data), &ev) != nil {
		t.Fatalf("not an end event: %+v", f)
	}
	return ev
}

func TestStreamEndOnMaxDuration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 3, 200)
	cfg := streamConfig(path)
	cfg.StreamMaxDurationSec = 1
	srv := newStreamServer(t, cfg, nil)
	cl := openStream(t, srv, nil, "")
	cl.until(isCheckpoint, 5*time.Second)
	appendLines(t, path, 4, 4, 200)
	fs := cl.until(func(f frame) bool { return f.Event == "end" }, 5*time.Second)
	ev := endOf(t, last(fs))
	if ev.Reason != "timeout" || ev.RetryAfterMs == nil || *ev.RetryAfterMs != 0 || ev.ResumeCursor == nil {
		t.Fatalf("end %+v", ev)
	}
	if _, ok := cl.next(time.Second); ok {
		t.Fatal("a frame follows end")
	}
	cl.checkShapes()

	appendLines(t, path, 5, 6, 200)
	again := openStream(t, srv, nil, *ev.ResumeCursor)
	got := logsOf(t, again.until(hasPath(reqPath(6)), 5*time.Second))
	if len(got) != 2 || got[0].Path != reqPath(5) {
		t.Fatalf("after resume %+v", got)
	}
}

func TestStreamEndOnShutdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 3, 200)
	srv := newStreamServer(t, streamConfig(path), nil)
	cl := openStream(t, srv, nil, "")
	cl.until(isCheckpoint, 5*time.Second)
	srv.cancelBase()
	ev := endOf(t, last(cl.until(func(f frame) bool { return f.Event == "end" }, 5*time.Second)))
	if ev.Reason != "server_shutdown" || ev.ResumeCursor == nil || ev.RetryAfterMs == nil || *ev.RetryAfterMs <= 0 {
		t.Fatalf("end %+v", ev)
	}
	cl.checkShapes()
}

func TestStreamClientLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 3, 200)
	cfg := streamConfig(path)
	cfg.StreamMaxClients = 1
	srv := newStreamServer(t, cfg, nil)
	first := openStream(t, srv, nil, "")
	first.until(isCheckpoint, 5*time.Second)

	resp, _ := tryOpen(t, srv, nil, "")
	var body errorBodyV1
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusServiceUnavailable || body.Error != "client_limit" ||
		body.RequestID == "" || body.RequestID != resp.Header.Get("X-Request-Id") || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("second stream: %d %+v", resp.StatusCode, body)
	}

	first.close()
	deadline := time.Now().Add(5 * time.Second)
	for srv.h.streamClients.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the closed stream still counts")
		}
		time.Sleep(10 * time.Millisecond)
	}
	openStream(t, srv, nil, "").until(isCheckpoint, 5*time.Second)
}

// TestAdHocStreamDoesNotMoveCheckpoint: an ad-hoc stream commits nothing
// and leaves the tracked position alone; a named durable reader commits
// and resumes from its checkpoint without a tail.
func TestAdHocStreamDoesNotMoveCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 10, 200)
	cfg := streamConfig(path)
	cfg.StateDir = t.TempDir()
	cfg.CheckpointFlushInterval = 10 * time.Millisecond
	sm, err := state.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sm.Close(context.Background()) })
	srv := newStreamServer(t, cfg, sm)

	adhoc := openStream(t, srv, nil, "")
	adhoc.until(isCheckpoint, 5*time.Second)
	appendLines(t, path, 11, 12, 200)
	adhoc.until(hasPath(reqPath(12)), 5*time.Second)
	adhoc.close()
	if st := sm.CheckpointStatus(); st == nil || st.Checkpoints != 0 {
		t.Fatalf("ad-hoc stream committed: %+v", st)
	}
	if pos := sm.GetFilePosition(path); pos != -1 {
		t.Fatalf("tracked position moved to %d", pos)
	}

	reader := q("reader", state.ReaderDashboardIngest, "tail", "3")
	durable := openStream(t, srv, reader, "")
	if got := logsOf(t, durable.until(isCheckpoint, 5*time.Second)); len(got) != 3 || !got[0].Historical {
		t.Fatalf("durable first attach %+v", got)
	}
	resp, _ := tryOpen(t, srv, reader, "")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second stream for the same reader: %d", resp.StatusCode)
	}
	appendLines(t, path, 13, 13, 200)
	durable.until(hasPath(reqPath(13)), 5*time.Second)
	durable.until(isCheckpoint, 5*time.Second)
	fi, _ := os.Stat(path)
	deadline := time.Now().Add(5 * time.Second)
	for {
		list, _ := sm.Checkpoints().List(state.ReaderDashboardIngest)
		if len(list) == 1 && list[0].Offset == fi.Size() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("durable checkpoint %+v, want offset %d", list, fi.Size())
		}
		time.Sleep(10 * time.Millisecond)
	}
	durable.checkShapes()
	durable.close()

	appendLines(t, path, 14, 14, 200)
	var again *sseClient
	deadline = time.Now().Add(5 * time.Second)
	for again == nil { // the first stream may still hold the reader
		resp, cl := tryOpen(t, srv, reader, "")
		if resp.StatusCode == http.StatusOK {
			again = cl
		} else if time.Now().After(deadline) {
			t.Fatalf("reopen: %d", resp.StatusCode)
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := logsOf(t, again.until(hasPath(reqPath(14)), 5*time.Second))
	if len(got) != 1 || got[0].Historical {
		t.Fatalf("durable resume sent %+v, want only the new record", got)
	}
}

// TestStreamBatchByteCapNoLossV1: records larger than the batch cap go out
// in later writes; none is dropped.
func TestStreamBatchByteCapNoLossV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	var b strings.Builder
	const n = 12
	for i := 1; i <= n; i++ {
		b.WriteString(accessLine(i, 700) + "\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := streamConfig(path)
	cfg.StreamMaxBytesPerBatch = 1024
	srv := newStreamServer(t, cfg, nil)
	cl := openStream(t, srv, nil, "")
	got := logsOf(t, cl.until(isCheckpoint, 5*time.Second))
	if len(got) != n {
		t.Fatalf("%d records, want %d", len(got), n)
	}
	cl.checkShapes()
}

func TestToContractRecordNulls(t *testing.T) {
	rec, err := logs.ParseRecord(`{"ClientAddr":"192.0.2.1:1","RequestMethod":"GET","RequestPath":"/x","DownstreamStatus":0,"Duration":0,"StartUTC":"2026-01-02T03:04:05Z"}`)
	if err != nil || rec == nil {
		t.Fatalf("parse: %v", err)
	}
	c, ok := toContractRecord(rec)
	if !ok {
		t.Fatal("access record refused")
	}
	if c.DownstreamStatus == nil || *c.DownstreamStatus != 0 || c.DurationMs == nil || *c.DurationMs != 0 {
		t.Fatalf("logged zeros must stay 0, got %v %v", c.DownstreamStatus, c.DurationMs)
	}
	if c.ServiceURL != nil || c.ClientUsername != nil || c.OriginStatus != nil || c.RequestPort != nil {
		t.Fatalf("absent values must be null: %+v", c)
	}
	if c.Timestamp == nil || *c.Timestamp != "2026-01-02T03:04:05.000Z" {
		t.Fatalf("timestamp %v", c.Timestamp)
	}
	errRec, err := logs.ParseRecord(`{"level":"error","msg":"boom","time":"2026-01-02T03:04:05Z"}`)
	if err == nil && errRec != nil {
		if _, ok := toContractRecord(errRec); ok {
			t.Fatal("Traefik's own log line sent as an access record")
		}
	}
}

func TestCursorRoundTripAndKey(t *testing.T) {
	dir := t.TempDir()
	key, err := LoadCursorKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, CursorKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 || len(key) != cursorKeyLen {
		t.Fatalf("key file %v %v, %d bytes", fi, err, len(key))
	}
	if again, _ := LoadCursorKey(dir); !bytes.Equal(again, key) {
		t.Fatal("the key changed on the second start")
	}
	s := cursorSigner{agentID: "0123456789abcdef0123456789abcdef", key: key}
	in := streamCursor{IssuedAt: time.Unix(1767323045, 0), Positions: []cursorPos{
		{ID: sourceID("/var/log/b.log"), Source: logs.RecordSource{Device: 66306, Inode: 1 << 40, Generation: 3}, Offset: 1 << 33, Mark: s.mark([]byte("line\n"))},
		{ID: sourceID("/var/log/a.log"), Source: logs.RecordSource{Device: 1, Inode: 2, Generation: 1}, Offset: 0},
	}}
	text := s.encode(in)
	if !cursorRe.MatchString(text) || len(text) > 1024 {
		t.Fatalf("cursor %q does not fit the contract", text)
	}
	out, err := s.decode(text)
	if err != nil || len(out.Positions) != 2 || !out.IssuedAt.Equal(in.IssuedAt) {
		t.Fatalf("decode: %+v %v", out, err)
	}
	for _, want := range in.Positions {
		found := false
		for _, got := range out.Positions {
			found = found || got == want
		}
		if !found {
			t.Fatalf("position %+v lost", want)
		}
	}
	other := cursorSigner{agentID: "other", key: key}
	if _, err := other.decode(text); err == nil {
		t.Fatal("a cursor of another agent ID was accepted")
	}
}

// TestLiveFromResponse: a record written once the stream has answered is
// live, never lost behind the boundary. The boundary is fixed before the
// answer, so a client that writes as soon as it is connected sees it.
func TestLiveFromResponse(t *testing.T) {
	for i := range 30 {
		path := filepath.Join(t.TempDir(), "access.log")
		appendLines(t, path, 1, 3, 200)
		srv := newStreamServer(t, streamConfig(path), nil)
		cl := openStream(t, srv, q("tail", "0"), "")
		appendLines(t, path, 4, 4, 200)
		got := logsOf(t, cl.until(hasPath(reqPath(4)), 5*time.Second))
		if len(got) != 1 || got[0].Path != reqPath(4) || got[0].Historical {
			t.Fatalf("run %d: got %+v, want record 4 once, live", i, got)
		}
		cl.close()
	}
}

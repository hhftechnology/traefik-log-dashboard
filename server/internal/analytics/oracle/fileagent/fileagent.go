// Package fileagent is a synthetic agent for the window-beyond-tail tests.
// It follows a real access log file on disk, one JSON record per line, and
// serves the agent's v1 log stream from what it read. Like the real agent
// it follows rotation: when the path names a new file it finishes the old
// one under its rotated name (path + ".1") and moves to the new file as the
// next generation; when the old file is already gone it sends a "rotated"
// gap whose times are unknown (null), as the real agent does. Only tests
// import it.
package fileagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SourceID names the one log source the agent follows.
const SourceID = "src-0a1e5000000000fa"

// entry is one item of what the agent read: a record or a gap.
type entry struct {
	gap    bool
	gen    int64
	offset int64 // the end of the record's line in its file
	record []byte
}

// Agent follows one file and serves its v1 log stream.
type Agent struct {
	path    string
	overlap int
	srv     *httptest.Server
	stop    chan struct{}
	done    chan struct{}

	poll sync.Mutex // held while the file is read; Pause holds it too

	// Only the follower touches these.
	cur     fs.FileInfo // the file being read, nil before it exists
	off     int64
	partial []byte

	mu      sync.Mutex
	log     []entry
	changed chan struct{}
	gen     int64
	opens   int
	err     error
}

// Options configure New.
type Options struct {
	// Overlap is how many records a resumed stream sends again before the
	// ones after its cursor, as a real agent may after a crash.
	Overlap int
	// Poll is how often the file is read (default 2 ms).
	Poll time.Duration
}

// New starts following path and serving the stream. Close it when done.
func New(path string, o Options) *Agent {
	if o.Poll <= 0 {
		o.Poll = 2 * time.Millisecond
	}
	a := &Agent{path: path, overlap: o.Overlap, stop: make(chan struct{}), done: make(chan struct{}),
		changed: make(chan struct{})}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	go a.follow(o.Poll)
	return a
}

// URL is the agent's base URL.
func (a *Agent) URL() string { return a.srv.URL }

// Close stops following and serving.
func (a *Agent) Close() {
	close(a.stop)
	<-a.done
	a.srv.CloseClientConnections()
	a.srv.Close()
}

// Pause stops reading the file until Resume; it returns once no read is
// under way.
func (a *Agent) Pause() { a.poll.Lock() }

// Resume undoes Pause.
func (a *Agent) Resume() { a.poll.Unlock() }

// Records is how many records the agent has read.
func (a *Agent) Records() int { return a.count(false) }

// Gaps is how many gaps the agent has reported.
func (a *Agent) Gaps() int { return a.count(true) }

func (a *Agent) count(gaps bool) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, e := range a.log {
		if e.gap == gaps {
			n++
		}
	}
	return n
}

// Generation is the generation of the file being read, 0 before any.
func (a *Agent) Generation() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gen
}

// Opens counts stream requests.
func (a *Agent) Opens() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.opens
}

// Err is the first error reading the file, if any.
func (a *Agent) Err() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

func (a *Agent) follow(every time.Duration) {
	defer close(a.done)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-a.stop:
			return
		case <-t.C:
		}
		a.poll.Lock()
		err := a.read()
		a.poll.Unlock()
		if err != nil {
			a.mu.Lock()
			if a.err == nil {
				a.err = err
			}
			a.mu.Unlock()
		}
	}
}

// read takes what was added to the file since the last read, following a
// rotation when the path names another file.
func (a *Agent) read() error {
	f, err := os.Open(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // between a rename and the new file
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	// A file that shrank below what was read is another file, even with
	// the same inode.
	if a.cur != nil && (!os.SameFile(a.cur, fi) || fi.Size() < a.off+int64(len(a.partial))) {
		if err := a.finishRotated(); err != nil {
			return err
		}
		a.cur = nil
	}
	if a.cur == nil {
		a.cur, a.off, a.partial = fi, 0, nil
		a.mu.Lock()
		a.gen++
		a.mu.Unlock()
	}
	return a.readFrom(f)
}

// finishRotated reads the rest of the file being read from its rotated
// name, or reports a gap when it is gone.
func (a *Agent) finishRotated() error {
	f, err := os.Open(a.path + ".1")
	switch {
	case err == nil:
		defer func() { _ = f.Close() }()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if os.SameFile(a.cur, fi) {
			return a.readFrom(f)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	a.mu.Lock()
	a.log = append(a.log, entry{gap: true, gen: a.gen, offset: a.off})
	a.wake()
	a.mu.Unlock()
	return nil
}

// readFrom reads the whole lines after the current offset of f.
func (a *Agent) readFrom(f *os.File) error {
	if _, err := f.Seek(a.off+int64(len(a.partial)), io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(f)
	if err != nil || len(data) == 0 {
		return err
	}
	data = append(a.partial, data...)
	a.mu.Lock()
	gen := a.gen
	a.mu.Unlock()
	var add []entry
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := data[:i]
		a.off += int64(i + 1)
		data = data[i+1:]
		if len(bytes.TrimSpace(line)) > 0 {
			add = append(add, entry{gen: gen, offset: a.off, record: bytes.Clone(line)})
		}
	}
	a.partial = bytes.Clone(data)
	if len(add) > 0 {
		a.mu.Lock()
		a.log = append(a.log, add...)
		a.wake()
		a.mu.Unlock()
	}
	return nil
}

func (a *Agent) wake() {
	close(a.changed)
	a.changed = make(chan struct{})
}

// A cursor is "o:<i>": the stream has sent the first i items of the log.
func cursor(i int) string { return "o:" + strconv.Itoa(i) }

func parseCursor(c string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(c, "o:"))
	return n, strings.HasPrefix(c, "o:") && err == nil && n >= 0
}

func source(gen int64) map[string]any {
	return map[string]any{"id": SourceID, "path": "/logs/access.log", "generation": gen}
}

func (a *Agent) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/logs/stream" {
		http.NotFound(w, r)
		return
	}
	a.mu.Lock()
	a.opens++
	held := len(a.log)
	a.mu.Unlock()
	next, resumed := 0, false
	if c := r.Header.Get("Last-Event-ID"); c != "" {
		n, ok := parseCursor(c)
		if !ok || n > held {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"cursor_invalid","message":"not a cursor of this agent"}`))
			return
		}
		next, resumed = n, true
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	seq := int64(0)
	write := func(event, id string, body map[string]any) error {
		var b strings.Builder
		if id != "" {
			b.WriteString("id: " + id + "\n")
		}
		data, _ := json.Marshal(body)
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
	logEvent := func(i int, e entry) error {
		seq++
		return write("log", cursor(i+1), map[string]any{"seq": seq, "agentId": "oracle", "source": source(e.gen),
			"offset": e.offset, "historical": false, "record": json.RawMessage(e.record)})
	}
	checkpoint := func(i int) error {
		return write("checkpoint", cursor(i), map[string]any{"seq": seq, "agentId": "oracle", "cursor": cursor(i)})
	}
	if checkpoint(next) != nil {
		return
	}
	// A resumed stream first sends the last Overlap records before its
	// cursor again; the reader must skip them.
	if resumed {
		a.mu.Lock()
		from := max(0, next-a.overlap)
		replay := append([]entry(nil), a.log[from:next]...)
		a.mu.Unlock()
		for k, e := range replay {
			if !e.gap && logEvent(from+k, e) != nil {
				return
			}
		}
	}
	for {
		a.mu.Lock()
		items, changed := a.log[next:], a.changed
		items = items[:min(len(items), 100)]
		a.mu.Unlock()
		if len(items) == 0 {
			select {
			case <-r.Context().Done():
				return
			case <-changed:
			case <-time.After(5 * time.Second):
				if _, err := w.Write([]byte(": ping\n\n")); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			}
			continue
		}
		for k, e := range items {
			var err error
			if e.gap {
				err = write("gap", "", map[string]any{"reason": "rotated", "afterSeq": seq, "source": source(e.gen),
					"from": nil, "to": nil, "skippedBytes": nil, "approxCount": nil})
			} else {
				err = logEvent(next+k, e)
			}
			if err != nil {
				return
			}
		}
		next += len(items)
		if checkpoint(next) != nil {
			return
		}
	}
}

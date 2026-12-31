//go:build linux

package logs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestRotationWithTwoReaders characterizes #226: the agent's follower and an
// independent reader (a tail -F style loop, standing in for CrowdSec or any
// other tool) read the same access log while it is rotated in four ways.
// Both readers must see every line exactly once, and every descriptor the
// agent holds on the log directory must be open read-only.
//
// Lines are written while both readers run. Before each rotation the test
// waits until both readers have caught up, as logrotate runs between bursts
// of traffic; the copy-truncate and in-place modes cannot promise more than
// that to a reader that is not the agent.
func TestRotationWithTwoReaders(t *testing.T) {
	const burst = 200
	modes := []struct {
		name   string
		rotate func(t *testing.T, w *logWriter)
		// truncates: the mode empties the live file. A tail -F loop only
		// notices that when it polls before the file has grown back past
		// its offset, so the writer waits for it; the agent is not waited
		// for, since it checks the bytes before its offset.
		truncates bool
		// noCopy: the mode leaves no rotated copy, so the agent cannot know
		// whether bytes were written after its last read and before the
		// truncation. It reports one gap of unknown end at its offset.
		noCopy bool
	}{
		{"rename and recreate", func(t *testing.T, w *logWriter) {
			w.rename(t)
			w.reopen(t)
		}, false, false},
		{"copy-truncate", func(t *testing.T, w *logWriter) {
			w.copyTruncate(t)
		}, true, false},
		{"truncate in place", func(t *testing.T, w *logWriter) {
			w.truncate(t)
		}, true, true},
		{"delayed writes after rotation", func(t *testing.T, w *logWriter) {
			// The writer keeps its descriptor after the rename, as Traefik
			// does until it receives USR1, and writes to the rotated file.
			w.rename(t)
			w.write(t, burst/2)
			time.Sleep(100 * time.Millisecond)
			w.reopen(t)
		}, false, false},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "access.log")
			fds := &testFDs{owned: map[uintptr]bool{}}
			w := newLogWriter(t, p, fds)

			fl := NewFollower(FollowOptions{
				Paths:        []string{p},
				PollInterval: 5 * time.Millisecond,
				DrainTimeout: 2 * time.Second,
			})
			agent := newCollector()
			stopAgent := runFollower(t, fl, agent)
			other := startTailReader(t, p, fds)

			w.write(t, burst)
			waitBoth(t, agent, other, w.last())
			sawAgentFD := checkAgentFDs(t, dir, fds)

			resets := other.resetCount()
			m.rotate(t, w)
			if m.truncates {
				other.waitReset(t, resets)
			}
			w.write(t, burst)
			waitBoth(t, agent, other, w.last())
			sawAgentFD = checkAgentFDs(t, dir, fds) || sawAgentFD

			w.write(t, burst)
			waitBoth(t, agent, other, w.last())
			sawAgentFD = checkAgentFDs(t, dir, fds) || sawAgentFD

			stopAgent()
			other.stop(t)
			w.close(t)

			if !sawAgentFD {
				t.Fatal("no descriptor of the agent was seen on the log directory; the open-flag check did not run")
			}
			agent.mu.Lock()
			agentSeqs := append([]int(nil), agent.seqs[p]...)
			gaps := append([]FollowBatch(nil), agent.gaps...)
			agent.mu.Unlock()
			checkGaps(t, gaps, m.noCopy, int64(burst*lineLen))
			exactlyOnce(t, "agent", agentSeqs, w.last())
			exactlyOnce(t, "independent reader", other.seqs(), w.last())
		})
	}
}

// lineLen is the length of one line logWriter writes.
const lineLen = len("seq=000001 level=info msg=request\n")

// checkGaps allows no gap, except the one a truncation with no copy must
// report: reason rotated, from the end of the first burst, end unknown.
func checkGaps(t *testing.T, gaps []FollowBatch, noCopy bool, firstBurst int64) {
	t.Helper()
	want := 0
	if noCopy {
		want = 1
	}
	for _, g := range gaps {
		t.Logf("agent gap: generation %d %+v", g.Source.Generation, *g.Gap)
	}
	if len(gaps) != want {
		t.Fatalf("agent reported %d gaps, want %d", len(gaps), want)
	}
	if noCopy {
		g := *gaps[0].Gap
		if g.Reason != GapRotated || g.From != firstBurst || g.To != -1 {
			t.Fatalf("gap %+v, want reason %q from %d to -1", g, GapRotated, firstBurst)
		}
	}
}

// waitBoth waits until both readers have delivered n lines or more.
func waitBoth(t *testing.T, agent *collector, other *tailReader, n int) {
	t.Helper()
	waitFor(t, agent, fmt.Sprintf("agent to reach %d lines", n), func() bool { return agent.count() >= n })
	deadline := time.Now().Add(20 * time.Second)
	for other.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("independent reader has %d lines, want %d", other.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// exactlyOnce checks that seqs holds 1..n, each once, in any order.
func exactlyOnce(t *testing.T, who string, seqs []int, n int) {
	t.Helper()
	got := append([]int(nil), seqs...)
	sort.Ints(got)
	if len(got) != n {
		t.Fatalf("%s: %d lines, want %d (%s)", who, len(got), n, summarize(got))
	}
	for i, s := range got {
		if s != i+1 {
			t.Fatalf("%s: line %d is seq %d, want %d: lost or duplicated (%s)", who, i, s, i+1, summarize(got))
		}
	}
}

// testFDs records the descriptors the test itself holds on the log
// directory, so that every other descriptor there is the agent's. mu is
// held while the test opens or closes one.
type testFDs struct {
	mu    sync.Mutex
	owned map[uintptr]bool
}

func (d *testFDs) open(name string, flag int) (*os.File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.OpenFile(name, flag, 0o644)
	if err == nil {
		d.owned[f.Fd()] = true
	}
	return f, err
}

func (d *testFDs) close(f *os.File) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.owned, f.Fd())
	return f.Close()
}

// checkAgentFDs lists /proc/self/fd and fails if a descriptor on dir that
// the test does not own was opened with any access mode but O_RDONLY. It
// returns whether it saw at least one such descriptor.
func checkAgentFDs(t *testing.T, dir string, fds *testFDs) bool {
	t.Helper()
	fds.mu.Lock()
	defer fds.mu.Unlock()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	saw := false
	for _, e := range entries {
		fd, err := strconv.ParseUint(e.Name(), 10, 64)
		if err != nil || fds.owned[uintptr(fd)] {
			continue
		}
		target, err := os.Readlink("/proc/self/fd/" + e.Name())
		if err != nil || !strings.HasPrefix(target, dir+string(os.PathSeparator)) {
			continue
		}
		flags, err := fdFlags(e.Name())
		if err != nil {
			continue // closed while listing
		}
		// The descriptor may have been closed and reused between the two
		// reads; only judge it if it still names the same file.
		if again, err := os.Readlink("/proc/self/fd/" + e.Name()); err != nil || again != target {
			continue
		}
		saw = true
		if flags&syscall.O_ACCMODE != syscall.O_RDONLY {
			t.Fatalf("agent holds %s open with flags %#o, want read-only", target, flags)
		}
	}
	return saw
}

func fdFlags(fd string) (int64, error) {
	b, err := os.ReadFile("/proc/self/fdinfo/" + fd)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "flags:"); ok {
			return strconv.ParseInt(strings.TrimSpace(v), 8, 64)
		}
	}
	return 0, errors.New("no flags line")
}

// logWriter appends numbered lines the way Traefik does: one descriptor
// opened for append, kept until it is told to reopen.
type logWriter struct {
	path string
	fds  *testFDs
	f    *os.File
	seq  int
}

func newLogWriter(t *testing.T, path string, fds *testFDs) *logWriter {
	t.Helper()
	w := &logWriter{path: path, fds: fds}
	w.reopen(t)
	return w
}

func (w *logWriter) last() int { return w.seq }

// write appends n lines, a few at a time, so readers see partial bursts.
func (w *logWriter) write(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		w.seq++
		if _, err := fmt.Fprintf(w.f, "seq=%06d level=info msg=request\n", w.seq); err != nil {
			t.Fatal(err)
		}
		if i%25 == 24 {
			time.Sleep(time.Millisecond)
		}
	}
}

// reopen opens the path again, creating it if needed (Traefik on USR1).
func (w *logWriter) reopen(t *testing.T) {
	t.Helper()
	if w.f != nil {
		if err := w.fds.close(w.f); err != nil {
			t.Fatal(err)
		}
	}
	f, err := w.fds.open(w.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	w.f = f
}

// rename moves the file aside as logrotate does without copytruncate.
func (w *logWriter) rename(t *testing.T) {
	t.Helper()
	if err := os.Rename(w.path, w.path+".1"); err != nil {
		t.Fatal(err)
	}
}

// copyTruncate copies the file aside, then truncates it in place.
func (w *logWriter) copyTruncate(t *testing.T) {
	t.Helper()
	src, err := w.fds.open(w.path, os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := w.fds.open(w.path+".1", os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*os.File{src, dst} {
		if err := w.fds.close(f); err != nil {
			t.Fatal(err)
		}
	}
	w.truncate(t)
}

// truncate empties the file in place; the writer's descriptor, opened for
// append, carries on from the new end.
func (w *logWriter) truncate(t *testing.T) {
	t.Helper()
	if err := os.Truncate(w.path, 0); err != nil {
		t.Fatal(err)
	}
}

func (w *logWriter) close(t *testing.T) {
	t.Helper()
	if err := w.fds.close(w.f); err != nil {
		t.Fatal(err)
	}
}

// tailReader is an independent reader in the style of tail -F: it follows
// the path, keeps reading a renamed file until it has been quiet for a
// while, and starts again from the top when the file shrinks.
type tailReader struct {
	mu     sync.Mutex
	got    []int
	resets int
	cancel context.CancelFunc
	done   chan error
}

func startTailReader(t *testing.T, path string, fds *testFDs) *tailReader {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r := &tailReader{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- r.run(ctx, path, fds) }()
	return r
}

type tailFile struct {
	f       *os.File
	rd      *bufio.Reader
	off     int64
	partial string
}

func (r *tailReader) run(ctx context.Context, path string, fds *testFDs) error {
	const quiet = 300 * time.Millisecond
	var cur, old *tailFile
	var oldQuietSince time.Time
	defer func() {
		for _, tf := range []*tailFile{cur, old} {
			if tf != nil {
				_ = fds.close(tf.f)
			}
		}
	}()
	open := func() (*tailFile, error) {
		f, err := fds.open(path, os.O_RDONLY)
		if err != nil {
			return nil, err
		}
		return &tailFile{f: f, rd: bufio.NewReader(f)}, nil
	}
	for {
		if cur == nil {
			if tf, err := open(); err == nil {
				cur = tf
			}
		}
		if cur != nil {
			fi, err := os.Stat(path)
			curFi, cerr := cur.f.Stat()
			switch {
			case cerr != nil:
				return cerr
			case err == nil && !os.SameFile(fi, curFi):
				// Renamed: drain the old file while the new one fills.
				if old != nil {
					if err := r.drain(old); err != nil {
						return err
					}
					_ = fds.close(old.f)
				}
				old, cur = cur, nil
				oldQuietSince = time.Now()
				continue
			case curFi.Size() < cur.off:
				// Truncated in place: start again from the top.
				if _, err := cur.f.Seek(0, io.SeekStart); err != nil {
					return err
				}
				cur.rd.Reset(cur.f)
				cur.off, cur.partial = 0, ""
				r.mu.Lock()
				r.resets++
				r.mu.Unlock()
			}
			if err := r.drain(cur); err != nil {
				return err
			}
		}
		if old != nil {
			before := old.off
			if err := r.drain(old); err != nil {
				return err
			}
			if old.off != before {
				oldQuietSince = time.Now()
			} else if time.Since(oldQuietSince) > quiet {
				_ = fds.close(old.f)
				old = nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// drain reads complete lines up to the end of tf.
func (r *tailReader) drain(tf *tailFile) error {
	for {
		s, err := tf.rd.ReadString('\n')
		tf.off += int64(len(s))
		if err == io.EOF {
			tf.partial += s
			return nil
		}
		if err != nil {
			return err
		}
		line := tf.partial + s
		tf.partial = ""
		n, perr := strconv.Atoi(strings.TrimPrefix(strings.Fields(line)[0], "seq="))
		if perr != nil {
			return fmt.Errorf("line %q: %w", line, perr)
		}
		r.mu.Lock()
		r.got = append(r.got, n)
		r.mu.Unlock()
	}
}

func (r *tailReader) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

func (r *tailReader) resetCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resets
}

// waitReset waits until the reader has noticed a truncation after the
// count was taken.
func (r *tailReader) waitReset(t *testing.T, since int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for r.resetCount() == since {
		if time.Now().After(deadline) {
			t.Fatal("independent reader never noticed the truncation")
		}
		time.Sleep(time.Millisecond)
	}
}

func (r *tailReader) seqs() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.got...)
}

func (r *tailReader) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	if err := <-r.done; err != nil {
		t.Fatalf("independent reader: %v", err)
	}
}

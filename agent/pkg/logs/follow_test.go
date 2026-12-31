package logs

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Issues and discussions these tests cover:
//   #67  agent starts before Traefik creates the log  TestFollowMissingAtBoot, TestFollowLateCreation
//   #36  logs stop after logrotate (rename)            TestFollowRenameReopen, TestTwoReadersRotation
//   #34  logs stop after copytruncate                  TestFollowCopyTruncate
//   #6   descriptors of deleted files kept open        TestFollowDescriptorBound, TestFollowLateCreation
//   D#85 restart after rotation                        TestFollowRestartResumesGeneration
//   D#46 file replaced by a new one                    TestFollowFileReplaced
//   D#17 compressed rotated files                      TestFollowGzipReadOnce
//   D#41 several access log files                      TestFollowMultipleFiles

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// collector is a consumer that records what it was given and the offsets it
// would commit.
type collector struct {
	mu      sync.Mutex
	seqs    map[string][]int
	gens    map[string][]int64
	gaps    []FollowBatch
	commits map[RecordSource]int64
	lines   int
	running chan error
}

func newCollector() *collector {
	return &collector{seqs: map[string][]int{}, gens: map[string][]int64{}, commits: map[RecordSource]int64{}}
}

func (c *collector) emit(b FollowBatch) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b.Gap != nil {
		c.gaps = append(c.gaps, b)
		return nil
	}
	if prev, ok := c.commits[b.Source]; ok && b.End < prev {
		return fmt.Errorf("offset for %+v moved back from %d to %d", b.Source, prev, b.End)
	}
	for _, l := range b.Lines {
		n, err := strconv.Atoi(strings.TrimPrefix(strings.Fields(l.Text)[0], "seq="))
		if err != nil {
			return fmt.Errorf("line %q: %w", l.Text, err)
		}
		c.seqs[b.Source.Path] = append(c.seqs[b.Source.Path], n)
		c.gens[b.Source.Path] = append(c.gens[b.Source.Path], b.Source.Generation)
		c.lines++
	}
	c.commits[b.Source] = b.End
	return nil
}

func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lines
}

func (c *collector) has(path string, seq int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.seqs[path] {
		if s == seq {
			return true
		}
	}
	return false
}

// resume returns what a reader that committed every batch would load.
func (c *collector) resume() []ResumePoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ResumePoint
	for src, off := range c.commits {
		out = append(out, ResumePoint{Source: src, Offset: off})
	}
	return out
}

// expect checks that path delivered exactly the sequence numbers from..to,
// once each and in order.
func (c *collector) expect(t *testing.T, path string, from, to int) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	got := c.seqs[path]
	if len(got) != to-from+1 {
		t.Fatalf("%s: %d records, want %d (%s)", filepath.Base(path), len(got), to-from+1, summarize(got))
	}
	for i, s := range got {
		if s != from+i {
			t.Fatalf("%s: record %d is seq %d, want %d (%s)", filepath.Base(path), i, s, from+i, summarize(got))
		}
	}
}

func (c *collector) generations(path string) []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []int64
	for _, g := range c.gens[path] {
		if len(out) == 0 || out[len(out)-1] != g {
			out = append(out, g)
		}
	}
	return out
}

func summarize(s []int) string {
	if len(s) > 12 {
		return fmt.Sprintf("%v ... %v", s[:6], s[len(s)-6:])
	}
	return fmt.Sprint(s)
}

func seqLines(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "seq=%06d level=info msg=request\n", i)
	}
	return b.String()
}

// appendTo writes to path the way Traefik does: opened for append.
func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// copyTruncate rotates path as logrotate's copytruncate does.
func copyTruncate(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
}

func newTestFollower(t *testing.T, o FollowOptions) (*Follower, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	if o.now == nil {
		o.now = clk.now
	}
	fl := NewFollower(o)
	t.Cleanup(fl.Close)
	return fl, clk
}

func mustPoll(t *testing.T, fl *Follower, c *collector) {
	t.Helper()
	if err := fl.poll(t.Context(), c.emit); err != nil {
		t.Fatalf("poll: %v", err)
	}
}

// runFollower runs fl until the returned stop function is called.
func runFollower(t *testing.T, fl *Follower, c *collector) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fl.Run(ctx, c.emit) }()
	c.mu.Lock()
	c.running = done
	c.mu.Unlock()
	return func() {
		cancel()
		if err := <-done; err != nil && err != context.Canceled {
			t.Fatalf("Run: %v", err)
		}
	}
}

func waitFor(t *testing.T, c *collector, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		c.mu.Lock()
		running := c.running
		c.mu.Unlock()
		select {
		case err := <-running:
			t.Fatalf("Run stopped while waiting for %s: %v", what, err)
		default:
		}
		if time.Now().After(deadline) {
			c.mu.Lock()
			defer c.mu.Unlock()
			for p, s := range c.seqs {
				t.Logf("%s: %d records (%s), generations %v", filepath.Base(p), len(s), summarize(s), c.gens[p][max(0, len(c.gens[p])-3):])
			}
			t.Fatalf("timed out waiting for %s; gaps %+v", what, c.gaps)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFollowRenameReopen(t *testing.T) {
	t.Run("steps", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 100))
		fl, clk := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, fl, c)

		// Traefik keeps its descriptor on the old file until it reopens.
		w, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = w.Close() }()
		_, _ = w.WriteString(seqLines(101, 150))
		if err := os.Rename(p, p+".1"); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, "")
		_, _ = w.WriteString(seqLines(151, 160))
		mustPoll(t, fl, c)
		if s := fl.Status().Sources[0]; s.State != FollowStateDraining {
			t.Fatalf("state %s, want draining while the new file is empty", s.State)
		}
		clk.advance(time.Second)
		_, _ = w.WriteString(seqLines(161, 170))
		mustPoll(t, fl, c)
		// USR1: Traefik reopens the path.
		_ = w.Close()
		appendTo(t, p, seqLines(171, 200))
		mustPoll(t, fl, c)
		mustPoll(t, fl, c)
		c.expect(t, p, 1, 200)
		if g := c.generations(p); fmt.Sprint(g) != "[1 2]" {
			t.Fatalf("generations %v, want [1 2]", g)
		}
		if s := fl.Status().Sources[0]; s.State != FollowStateFollowing || s.Source.Generation != 2 {
			t.Fatalf("status %+v", s)
		}
	})
	t.Run("while appending", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, "")
		fl := NewFollower(FollowOptions{Paths: []string{p}, PollInterval: time.Millisecond, DrainTimeout: 50 * time.Millisecond})
		c := newCollector()
		stop := runFollower(t, fl, c)
		const total, every = 3000, 300
		w, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		genStart := 1
		for i := 1; i <= total; i++ {
			if i%every == 0 {
				waitFor(t, c, "the current file to be read", func() bool { return c.has(p, genStart) })
				_ = os.Remove(p + ".1")
				if err := os.Rename(p, p+".1"); err != nil {
					t.Fatal(err)
				}
				_, _ = w.WriteString(seqLines(i, i)) // still on the old file
				appendTo(t, p, "")
				_ = w.Close()
				if w, err = os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0); err != nil {
					t.Fatal(err)
				}
				genStart = i + 1
				continue
			}
			_, _ = w.WriteString(seqLines(i, i))
		}
		_ = w.Close()
		waitFor(t, c, "every record", func() bool { return c.count() >= total })
		stop()
		c.expect(t, p, 1, total)
		// The last rotation leaves an empty generation.
		if g := c.generations(p); len(g) != total/every {
			t.Fatalf("%d generations, want %d", len(g), total/every)
		}
	})
}

func TestFollowCopyTruncate(t *testing.T) {
	t.Run("copy recovers unread lines", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 50))
		fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, fl, c)
		appendTo(t, p, seqLines(51, 80))
		copyTruncate(t, p)
		appendTo(t, p, seqLines(81, 100))
		mustPoll(t, fl, c)
		c.expect(t, p, 1, 100)
		if len(c.gaps) != 0 {
			t.Fatalf("gaps %+v", c.gaps)
		}
		if g := c.generations(p); fmt.Sprint(g) != "[1 2]" {
			t.Fatalf("generations %v", g)
		}
	})
	t.Run("refilled past the offset before the poll", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 10))
		fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, fl, c)
		copyTruncate(t, p)
		appendTo(t, p, seqLines(11, 60))
		mustPoll(t, fl, c)
		c.expect(t, p, 1, 60)
		if len(c.gaps) != 0 {
			t.Fatalf("gaps %+v", c.gaps)
		}
	})
	t.Run("no copy: gap with the first lost byte", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 50))
		fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, fl, c)
		read := int64(len(seqLines(1, 50)))
		appendTo(t, p, seqLines(51, 60))
		if err := os.Truncate(p, 0); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, seqLines(61, 70))
		mustPoll(t, fl, c)
		if len(c.gaps) != 1 || c.gaps[0].Gap.Reason != GapRotated || c.gaps[0].Gap.From != read || c.gaps[0].Gap.To != -1 || c.gaps[0].Source.Generation != 1 {
			t.Fatalf("gaps %+v, want one rotated gap from %d", c.gaps, read)
		}
		c.mu.Lock()
		got := fmt.Sprint(c.seqs[p][48:])
		c.mu.Unlock()
		if got != "[49 50 61 62 63 64 65 66 67 68 69 70]" {
			t.Fatalf("records %s", got)
		}
	})
	t.Run("while appending", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, "")
		fl := NewFollower(FollowOptions{Paths: []string{p}, PollInterval: time.Millisecond})
		c := newCollector()
		stop := runFollower(t, fl, c)
		const total, every = 3000, 300
		w, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = w.Close() }()
		genStart := 1
		for i := 1; i <= total; i++ {
			if i%every == 0 {
				waitFor(t, c, "the current generation to be read", func() bool { return c.has(p, genStart) })
				copyTruncate(t, p)
				genStart = i
			}
			_, _ = w.WriteString(seqLines(i, i))
		}
		waitFor(t, c, "every record", func() bool { return c.count() >= total })
		stop()
		c.expect(t, p, 1, total)
		if len(c.gaps) != 0 {
			t.Fatalf("gaps %+v", c.gaps)
		}
	})
}

func TestFollowMissingAtBoot(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
	c := newCollector()
	mustPoll(t, fl, c)
	mustPoll(t, fl, c)
	if s := fl.Status(); len(s.Sources) != 1 || s.Sources[0].State != FollowStateWaiting {
		t.Fatalf("status %+v, want waiting", s)
	}
	appendTo(t, p, seqLines(1, 5))
	mustPoll(t, fl, c)
	c.expect(t, p, 1, 5)
	if s := fl.Status().Sources[0]; s.State != FollowStateFollowing || s.Source.Generation != 1 {
		t.Fatalf("status %+v", s)
	}
}

func TestFollowLateCreation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "traefik", "access.log")
	fl, clk := newTestFollower(t, FollowOptions{Paths: []string{p}})
	c := newCollector()
	mustPoll(t, fl, c) // the directory does not exist yet either
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	appendTo(t, p, seqLines(1, 10))
	mustPoll(t, fl, c)
	// Removed: drained, then closed, then waiting again.
	appendTo(t, p, seqLines(11, 12))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	mustPoll(t, fl, c)
	if s := fl.Status().Sources[0]; s.State != FollowStateDraining {
		t.Fatalf("state %s, want draining", s.State)
	}
	clk.advance(DefaultDrainTimeout)
	mustPoll(t, fl, c)
	if s := fl.Status().Sources[0]; s.State != FollowStateWaiting || len(fl.held) != 0 {
		t.Fatalf("state %s, %d files held, want waiting and none", s.State, len(fl.held))
	}
	appendTo(t, p, seqLines(13, 20))
	mustPoll(t, fl, c)
	c.expect(t, p, 1, 20)
	if g := c.generations(p); fmt.Sprint(g) != "[1 2]" {
		t.Fatalf("generations %v", g)
	}
}

func TestFollowFileReplaced(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "access.log")
	appendTo(t, p, seqLines(1, 10))
	fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
	c := newCollector()
	mustPoll(t, fl, c)
	appendTo(t, p, seqLines(11, 15))
	tmp := filepath.Join(dir, "access.tmp")
	appendTo(t, tmp, seqLines(16, 30))
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	mustPoll(t, fl, c)
	c.expect(t, p, 1, 30)
	if g := c.generations(p); fmt.Sprint(g) != "[1 2]" {
		t.Fatalf("generations %v", g)
	}
	if len(fl.held) != 1 {
		t.Fatalf("%d files held, want 1", len(fl.held))
	}
}

func TestFollowMultipleFiles(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")
	if err := os.Mkdir(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	single := filepath.Join(dir, "edge.log")
	appendTo(t, single, seqLines(1, 3))
	for i, name := range []string{"a.log", "b.log", "c.log"} {
		appendTo(t, filepath.Join(logDir, name), seqLines(10*(i+1), 10*(i+1)+4))
	}
	appendTo(t, filepath.Join(logDir, "notes.txt"), "seq=999999\n")
	appendTo(t, filepath.Join(logDir, "a.log.1"), "seq=999998\n")
	fl, _ := newTestFollower(t, FollowOptions{Paths: SplitPaths(single + "," + logDir), MaxFiles: 3})
	c := newCollector()
	mustPoll(t, fl, c)
	c.expect(t, single, 1, 3)
	c.expect(t, filepath.Join(logDir, "a.log"), 10, 14)
	c.expect(t, filepath.Join(logDir, "b.log"), 20, 24)
	if c.has(filepath.Join(logDir, "c.log"), 30) {
		t.Fatal("read a file beyond the cap")
	}
	if s := fl.Status(); s.Excess != 1 || len(s.Sources) != 3 {
		t.Fatalf("status %+v, want 3 sources and 1 excess", s)
	}
	// A file that leaves the directory no longer counts against the cap.
	if err := os.Remove(filepath.Join(logDir, "c.log")); err != nil {
		t.Fatal(err)
	}
	appendTo(t, filepath.Join(logDir, "a.log"), seqLines(15, 16))
	mustPoll(t, fl, c)
	c.expect(t, filepath.Join(logDir, "a.log"), 10, 16)
	if s := fl.Status(); s.Excess != 0 {
		t.Fatalf("excess %d after removal", s.Excess)
	}
	// Renamed from one followed name to another: the file moves to the new
	// name where it was, nothing is read twice.
	appendTo(t, filepath.Join(logDir, "b.log"), seqLines(25, 26))
	if err := os.Rename(filepath.Join(logDir, "b.log"), filepath.Join(logDir, "d.log")); err != nil {
		t.Fatal(err)
	}
	appendTo(t, filepath.Join(logDir, "d.log"), seqLines(27, 28))
	mustPoll(t, fl, c)
	mustPoll(t, fl, c)
	c.mu.Lock()
	b, d := fmt.Sprint(c.seqs[filepath.Join(logDir, "b.log")]), fmt.Sprint(c.seqs[filepath.Join(logDir, "d.log")])
	c.mu.Unlock()
	if b+d != "[20 21 22 23 24][25 26 27 28]" && b+d != "[20 21 22 23 24 25 26 27 28][]" {
		t.Fatalf("b.log %s, d.log %s", b, d)
	}
	if len(fl.held) != 3 {
		t.Fatalf("%d files held, want 3", len(fl.held))
	}
}

func TestFollowGzipReadOnce(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "access.log")
	appendTo(t, p, seqLines(1, 5))
	gz := filepath.Join(dir, "access.log.1.gz")
	writeGzip(t, gz, seqLines(100, 110))

	off, _ := newTestFollower(t, FollowOptions{Paths: []string{dir}})
	c0 := newCollector()
	mustPoll(t, off, c0)
	if c0.has(gz, 100) {
		t.Fatal("read a compressed file with compressed reading off")
	}

	fl, _ := newTestFollower(t, FollowOptions{Paths: []string{dir}, ReadCompressed: true})
	c := newCollector()
	for range 3 {
		mustPoll(t, fl, c)
	}
	c.expect(t, gz, 100, 110)
	c.expect(t, p, 1, 5)
	if s := fl.Status(); s.CompressedPending != 0 {
		t.Fatalf("%d compressed files pending", s.CompressedPending)
	}
	fl.Close()

	// After a restart, and after the rotation renames it, it is not read
	// again.
	moved := filepath.Join(dir, "access.log.2.gz")
	if err := os.Rename(gz, moved); err != nil {
		t.Fatal(err)
	}
	again, _ := newTestFollower(t, FollowOptions{Paths: []string{dir}, ReadCompressed: true, Resume: c.resume()})
	c2 := newCollector()
	mustPoll(t, again, c2)
	if c2.count() != 0 {
		t.Fatalf("read %d records again after a restart", c2.count())
	}

	// A file compressed while the follower runs holds lines it already read
	// from the live file, so it is not read.
	writeGzip(t, filepath.Join(dir, "access.log.1.gz"), seqLines(1, 5))
	mustPoll(t, again, c2)
	if c2.count() != 0 {
		t.Fatalf("read %d records of a file compressed after the start", c2.count())
	}

	// A file follower with compressed reading and no checkpoints reads the
	// file's rotated compressed siblings.
	sib, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, ReadCompressed: true})
	c3 := newCollector()
	mustPoll(t, sib, c3)
	c3.expect(t, moved, 100, 110)
	c3.expect(t, filepath.Join(dir, "access.log.1.gz"), 1, 5)
}

func writeGzip(t *testing.T, path, s string) {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte(s))
	_ = zw.Close()
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFollowDelayedWrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	appendTo(t, p, "seq=000001\nseq=0000")
	fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
	var batches []FollowBatch
	emit := func(b FollowBatch) error { batches = append(batches, b); return nil }
	if err := fl.poll(t.Context(), emit); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 1 || len(batches[0].Lines) != 1 || batches[0].End != 11 {
		t.Fatalf("batches %+v, want one line ending at 11", batches)
	}
	if err := fl.poll(t.Context(), emit); err != nil || len(batches) != 1 {
		t.Fatalf("a partial line was delivered: %+v %v", batches, err)
	}
	appendTo(t, p, "02\nseq=000003\n")
	if err := fl.poll(t.Context(), emit); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 {
		t.Fatalf("%d batches", len(batches))
	}
	got := batches[1].Lines
	if len(got) != 2 || got[0].Text != "seq=000002" || got[0].Offset != 11 || got[1].Offset != 22 || batches[1].End != 33 {
		t.Fatalf("lines %+v end %d", got, batches[1].End)
	}
}

func TestTwoReadersRotation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	appendTo(t, p, seqLines(1, 20))
	a, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
	b, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, BatchLines: 3})
	ca, cb := newCollector(), newCollector()
	mustPoll(t, a, ca)
	appendTo(t, p, seqLines(21, 30))
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	appendTo(t, p, seqLines(31, 40))
	mustPoll(t, b, cb) // b first sees the path after the rotation
	mustPoll(t, a, ca)
	a.Close() // one reader stopping does not touch the other
	appendTo(t, p, seqLines(41, 45))
	mustPoll(t, b, cb)
	ca.expect(t, p, 1, 40)
	cb.expect(t, p, 31, 45)
	if g := cb.generations(p); fmt.Sprint(g) != "[1]" {
		t.Fatalf("second reader generations %v, want [1]", g)
	}
}

func TestFollowRestartResumesGeneration(t *testing.T) {
	t.Run("same file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 10))
		a, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, a, c)
		if err := os.Rename(p, p+".1"); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, seqLines(11, 20))
		mustPoll(t, a, c)
		a.Close()
		appendTo(t, p, seqLines(21, 30))

		b, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, Resume: c.resume()})
		c2 := newCollector()
		mustPoll(t, b, c2)
		c2.expect(t, p, 21, 30)
		if g := c2.generations(p); fmt.Sprint(g) != "[2]" {
			t.Fatalf("generations %v, want [2]", g)
		}
	})
	t.Run("renamed while stopped", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 10))
		a, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, a, c)
		a.Close()
		appendTo(t, p, seqLines(11, 15))
		if err := os.Rename(p, p+".1"); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, seqLines(16, 20))
		b, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, Resume: c.resume()})
		c2 := newCollector()
		mustPoll(t, b, c2)
		c2.expect(t, p, 11, 20)
		if g := c2.generations(p); fmt.Sprint(g) != "[1 2]" || len(c2.gaps) != 0 {
			t.Fatalf("generations %v gaps %+v", g, c2.gaps)
		}
	})
	t.Run("old file gone", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 10))
		a, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, a, c)
		a.Close()
		// Moved away, not next to the path (and not removed, so its inode
		// is not reused by the new file).
		if err := os.Rename(p, filepath.Join(t.TempDir(), "elsewhere")); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, seqLines(11, 12))
		b, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, Resume: c.resume()})
		c2 := newCollector()
		mustPoll(t, b, c2)
		if len(c2.gaps) != 1 || c2.gaps[0].Gap.Reason != GapRotatedWhileStopped || c2.gaps[0].Gap.From != int64(len(seqLines(1, 10))) {
			t.Fatalf("gaps %+v", c2.gaps)
		}
		c2.expect(t, p, 11, 12)
	})
	t.Run("truncated while stopped", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 10))
		a, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, a, c)
		a.Close()
		if err := os.Truncate(p, 0); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, seqLines(11, 12))
		b, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, Resume: c.resume()})
		c2 := newCollector()
		mustPoll(t, b, c2)
		if len(c2.gaps) != 1 || c2.gaps[0].Gap.Reason != GapRotated {
			t.Fatalf("gaps %+v", c2.gaps)
		}
		c2.expect(t, p, 11, 12)
		if g := c2.generations(p); fmt.Sprint(g) != "[2]" {
			t.Fatalf("generations %v", g)
		}
	})
}

// slowFile delays every read, as a slow or remote disk does.
type slowFile struct {
	*os.File
	delay time.Duration
}

func (s slowFile) ReadAt(b []byte, off int64) (int, error) {
	time.Sleep(s.delay)
	return s.File.ReadAt(b, off)
}

func TestFollowSlowDisk(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	appendTo(t, p, "")
	fl := NewFollower(FollowOptions{Paths: []string{p}, PollInterval: time.Millisecond, DrainTimeout: 20 * time.Millisecond, BatchLines: 7,
		open: func(name string) (followFile, error) {
			f, err := os.Open(name)
			if err != nil {
				return nil, err
			}
			return slowFile{File: f, delay: time.Millisecond}, nil
		}})
	c := newCollector()
	stop := runFollower(t, fl, c)
	const total = 600
	genStart := 1
	for i := 1; i <= total; i++ {
		if i%200 == 0 {
			waitFor(t, c, "the current file to be read", func() bool { return c.has(p, genStart) })
			if err := os.Rename(p, fmt.Sprintf("%s.%d", p, i)); err != nil {
				t.Fatal(err)
			}
			genStart = i
		}
		appendTo(t, p, seqLines(i, i))
	}
	waitFor(t, c, "every record", func() bool { return c.count() >= total })
	stop()
	c.expect(t, p, 1, total)
}

type fileSnap struct {
	size  int64
	mode  fs.FileMode
	mtime time.Time
}

func snapDir(t *testing.T, dir string) map[string]fileSnap {
	t.Helper()
	out := map[string]fileSnap{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = fileSnap{fi.Size(), fi.Mode(), fi.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFollowNeverWritesLogs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "access.log")
	appendTo(t, p, seqLines(1, 10))
	appendTo(t, p+".1", seqLines(1, 3))
	writeGzip(t, p+".2.gz", seqLines(1, 3))
	for _, f := range []string{p, p + ".1", p + ".2.gz"} {
		if err := os.Chmod(f, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	before := snapDir(t, dir)

	fl, _ := newTestFollower(t, FollowOptions{Paths: []string{dir, p}, ReadCompressed: true})
	c := newCollector()
	for range 3 {
		mustPoll(t, fl, c)
	}
	fl.Close()
	resumed, _ := newTestFollower(t, FollowOptions{Paths: []string{p}, Resume: c.resume(), ReadCompressed: true})
	mustPoll(t, resumed, newCollector())
	resumed.Close()

	after := snapDir(t, dir)
	if len(before) != len(after) {
		t.Fatalf("entries changed: %d before, %d after", len(before), len(after))
	}
	for name, b := range before {
		if a, ok := after[name]; !ok || a != b {
			t.Fatalf("%s changed: %+v, now %+v", name, b, a)
		}
	}
	c.expect(t, p, 1, 10)
}

func TestSplitPathsAndFirstFile(t *testing.T) {
	dir := t.TempDir()
	b := filepath.Join(dir, "b.log")
	appendTo(t, b, "x\n")
	if got := SplitPaths(" /a.log ,," + b + " "); fmt.Sprint(got) != fmt.Sprint([]string{"/a.log", b}) {
		t.Fatalf("SplitPaths = %q", got)
	}
	if got := firstFile(filepath.Join(dir, "a.log") + "," + b); got != b {
		t.Fatalf("firstFile = %s", got)
	}
	if got := firstFile(b); got != b {
		t.Fatalf("firstFile single = %s", got)
	}
}

func TestStreamFromPositionAfterTruncation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	appendTo(t, p, jsonLines(1, 10))
	_, pos, err := StreamFromPosition(t.Context(), p, 0, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, 0); err != nil {
		t.Fatal(err)
	}
	appendTo(t, p, jsonLines(11, 13))
	got, next, err := StreamFromPosition(t.Context(), p, pos, 100, 1<<20)
	if err != nil || len(got) != 3 || next != int64(len(jsonLines(11, 13))) {
		t.Fatalf("after truncation: %d records to %d, %v; want 3", len(got), next, err)
	}
}

func TestGetLogsWithLimitList(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	appendTo(t, a, jsonLines(1, 4))
	appendTo(t, b, jsonLines(5, 6))
	spec := a + "," + filepath.Join(dir, "missing.log") + "," + b
	res, err := GetLogsWithLimit(spec, nil, false, false, 3)
	if err != nil || len(res.Logs) != 5 || len(res.Positions) != 2 {
		t.Fatalf("first read: %d logs, %+v, %v", len(res.Logs), res.Positions, err)
	}
	appendTo(t, b, jsonLines(7, 7))
	res, err = GetLogsWithLimit(spec, res.Positions, false, false, 3)
	if err != nil || len(res.Logs) != 1 {
		t.Fatalf("second read: %d logs, %v", len(res.Logs), err)
	}
	sizes, err := GetLogSizes(spec)
	if err != nil || sizes.Summary.TotalFiles != 2 || sizes.Summary.LogFilesCount != 2 {
		t.Fatalf("sizes %+v, %v", sizes, err)
	}
	names := []string{sizes.Files[0].Name, sizes.Files[1].Name}
	sort.Strings(names)
	if fmt.Sprint(names) != "[a.log b.log]" {
		t.Fatalf("names %v", names)
	}
}

func jsonLines(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, `{"StartUTC":"2026-12-23T00:00:00Z","RequestPath":"/r/%d","DownstreamStatus":200}`+"\n", i)
	}
	return b.String()
}

// TestFollowCopyTakesPlace: a copy of the log that replaces it while it is
// followed is read on from where the two part, also when the old file got
// more lines after the copy or the copy is seen half written.
func TestFollowCopyTakesPlace(t *testing.T) {
	swap := func(t *testing.T, p, content string) {
		t.Helper()
		if err := os.Rename(p, p+".orig"); err != nil {
			t.Fatal(err)
		}
		appendTo(t, p, content)
	}
	follow := func(t *testing.T) (string, *Follower, *collector) {
		p := filepath.Join(t.TempDir(), "access.log")
		appendTo(t, p, seqLines(1, 200))
		fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
		c := newCollector()
		mustPoll(t, fl, c)
		return p, fl, c
	}
	t.Run("complete", func(t *testing.T) {
		p, fl, c := follow(t)
		appendTo(t, p, seqLines(201, 205))
		swap(t, p, seqLines(1, 205))
		appendTo(t, p, seqLines(206, 210))
		mustPoll(t, fl, c)
		mustPoll(t, fl, c)
		c.expect(t, p, 1, 210)
	})
	t.Run("old file went on", func(t *testing.T) {
		p, fl, c := follow(t)
		appendTo(t, p, seqLines(201, 203))
		swap(t, p, seqLines(1, 201)+seqLines(204, 206))
		mustPoll(t, fl, c)
		mustPoll(t, fl, c)
		c.expect(t, p, 1, 206)
	})
	t.Run("half written", func(t *testing.T) {
		p, fl, c := follow(t)
		all := seqLines(1, 203)
		swap(t, p, all[:len(all)/2])
		mustPoll(t, fl, c)
		appendTo(t, p, all[len(all)/2:])
		mustPoll(t, fl, c)
		mustPoll(t, fl, c)
		c.expect(t, p, 1, 203)
	})
}

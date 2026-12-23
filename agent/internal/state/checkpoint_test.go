package state

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

var (
	srcAccess = Source{Path: "/var/log/traefik/access.log", Device: 2049, Inode: 1001, Generation: 1}
	srcError  = Source{Path: "/var/log/traefik/traefik.log", Device: 2049, Inode: 1002, Generation: 1}
)

func openStore(t *testing.T, o CheckpointOptions) *Checkpoints {
	t.Helper()
	c, err := OpenCheckpoints(o)
	if err != nil {
		t.Fatalf("OpenCheckpoints: %v", err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func readCheckpointFile(t *testing.T, path string) checkpointFile {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test file
	if err != nil {
		t.Fatalf("read checkpoint file: %v", err)
	}
	var f checkpointFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("checkpoint file is not valid JSON: %v\n%s", err, data)
	}
	return f
}

func offsetIn(f checkpointFile, reader string, src Source) (int64, bool) {
	for _, cp := range f.Checkpoints {
		if cp.Reader == reader && cp.Source == src {
			return cp.Offset, true
		}
	}
	return 0, false
}

func flush(t *testing.T, c *Checkpoints) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

// TestCheckpointWritesSerialized commits from 200 goroutines on two sources
// while another goroutine keeps reading the file. Every read must be valid
// JSON and no offset may go backwards between reads.
func TestCheckpointWritesSerialized(t *testing.T) {
	dir := t.TempDir()
	c := openStore(t, CheckpointOptions{Dir: dir, FlushInterval: time.Millisecond})
	sources := []Source{srcAccess, srcError}
	var next [2]atomic.Int64

	stop := make(chan struct{})
	var readErr error
	var reads int
	var rwg sync.WaitGroup
	rwg.Add(1)
	go func() {
		defer rwg.Done()
		last := map[Source]int64{}
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(c.Path())
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				readErr = err
				return
			}
			var f checkpointFile
			if err := json.Unmarshal(data, &f); err != nil {
				readErr = fmt.Errorf("invalid JSON after %d reads: %w", reads, err)
				return
			}
			if f.Version != CheckpointFormatVersion {
				readErr = fmt.Errorf("version %d", f.Version)
				return
			}
			for _, cp := range f.Checkpoints {
				if cp.Offset < last[cp.Source] {
					readErr = fmt.Errorf("offset for %s went back from %d to %d", cp.Source.Path, last[cp.Source], cp.Offset)
					return
				}
				last[cp.Source] = cp.Offset
			}
			reads++
		}
	}()

	var wg sync.WaitGroup
	for i := range 200 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := i % 2
			for range 20 {
				off := next[k].Add(10)
				err := c.Commit(ReaderDashboardIngest, sources[k], off, 1)
				if err != nil && !errors.Is(err, ErrOffsetBackwards) {
					t.Errorf("Commit: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	flush(t, c)
	close(stop)
	rwg.Wait()
	if readErr != nil {
		t.Fatal(readErr)
	}
	f := readCheckpointFile(t, c.Path())
	for k, src := range sources {
		got, ok := offsetIn(f, ReaderDashboardIngest, src)
		mem, _, _ := c.Get(ReaderDashboardIngest, src)
		if !ok || got != mem.Offset || got > next[k].Load() {
			t.Errorf("%s: file offset %d (present %v), memory %d, highest committed %d", src.Path, got, ok, mem.Offset, next[k].Load())
		}
	}
	t.Logf("%d concurrent reads of the file, all valid", reads)
}

// TestPerReaderProgressIndependent checks that two named readers on one
// source keep their own offsets, in memory and across a restart.
func TestPerReaderProgressIndependent(t *testing.T) {
	dir := t.TempDir()
	c, err := OpenCheckpoints(CheckpointOptions{Dir: dir, FlushInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 100, 4); err != nil {
		t.Fatal(err)
	}
	if err := c.Commit("cli-tail", srcAccess, 10, 1); err != nil {
		t.Fatal(err)
	}
	// One reader moving on never moves the other.
	if err := c.Commit("cli-tail", srcAccess, 40, 2); err != nil {
		t.Fatal(err)
	}
	check := func(c *Checkpoints, when string) {
		a, _, _ := c.Get(ReaderDashboardIngest, srcAccess)
		b, _, _ := c.Get("cli-tail", srcAccess)
		if a.Offset != 100 || a.Records != 4 || b.Offset != 40 || b.Records != 3 {
			t.Errorf("%s: dashboard-ingest %d/%d, cli-tail %d/%d; want 100/4 and 40/3", when, a.Offset, a.Records, b.Offset, b.Records)
		}
	}
	check(c, "in memory")
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	check(openStore(t, CheckpointOptions{Dir: dir}), "after restart")
}

// TestCheckpointAdvancesOnlyForConsumed reads a log with the exact-offset
// line reader and commits after each record its consumer handled. When the
// consumer fails on the third record, the checkpoint stays after the second,
// and a restart resumes at the third. An incomplete last line is never
// consumed.
func TestCheckpointAdvancesOnlyForConsumed(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "access.log")
	lines := []string{`{"a":1}`, `{"a":2}`, `{"a":3}`, `{"a":4}`}
	content := strings.Join(lines, "\n") + "\n" + `{"partial":`
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	c, err := OpenCheckpoints(CheckpointOptions{Dir: stateDir, FlushInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	consume := func(c *Checkpoints, failOn string) (handled []string) {
		t.Helper()
		start := int64(0)
		if cp, ok, err := c.Get(ReaderDashboardIngest, srcAccess); err != nil {
			t.Fatal(err)
		} else if ok {
			start = cp.Offset
		}
		f, err := os.Open(logPath) //nolint:gosec // test file
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close() //nolint:errcheck // read-only
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		lr := logs.NewLineReader(f, start, 0)
		for {
			line, err := lr.Next()
			if errors.Is(err, io.EOF) {
				return handled
			}
			if err != nil {
				t.Fatal(err)
			}
			if line.Text == failOn {
				return handled // the consumer failed: nothing is committed for it
			}
			handled = append(handled, line.Text)
			if err := c.Commit(ReaderDashboardIngest, srcAccess, line.Offset+line.Length, 1); err != nil {
				t.Fatal(err)
			}
		}
	}

	got := consume(c, lines[2])
	cp, _, _ := c.Get(ReaderDashboardIngest, srcAccess)
	wantOff := int64(len(lines[0]) + len(lines[1]) + 2)
	if len(got) != 2 || cp.Offset != wantOff || cp.Records != 2 {
		t.Fatalf("handled %v, checkpoint %d/%d records; want 2 records at %d", got, cp.Offset, cp.Records, wantOff)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	c2 := openStore(t, CheckpointOptions{Dir: stateDir, FlushInterval: time.Hour})
	got = consume(c2, "")
	cp, _, _ = c2.Get(ReaderDashboardIngest, srcAccess)
	full := int64(len(strings.Join(lines, "\n")) + 1)
	if strings.Join(got, ",") != lines[2]+","+lines[3] || cp.Offset != full || cp.Records != 4 {
		t.Fatalf("after restart handled %v, checkpoint %d/%d; want lines 3-4 and offset %d (before the partial line)", got, cp.Offset, cp.Records, full)
	}
}

// TestCheckpointAtomicReplace makes the rename fail. The old file stays
// whole, no temp file is left, the status reports the failure, and the next
// write succeeds once the disk recovers. Modes are 0600 and 0700.
func TestCheckpointAtomicReplace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v4", "agent")
	var failRename atomic.Bool
	c := openStore(t, CheckpointOptions{Dir: dir, FlushInterval: time.Hour, rename: func(a, b string) error {
		if failRename.Load() {
			return errors.New("injected rename failure")
		}
		return os.Rename(a, b)
	}})
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 100, 1); err != nil {
		t.Fatal(err)
	}
	flush(t, c)
	before, err := os.ReadFile(c.Path())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(c.Path()); fi.Mode().Perm() != 0o600 {
			t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Errorf("dir mode %v, want 0700", fi.Mode().Perm())
		}
	}

	failRename.Store(true)
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 200, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(context.Background()); err == nil {
		t.Fatal("Flush succeeded with a failing rename")
	}
	after, _ := os.ReadFile(c.Path())
	if string(after) != string(before) {
		t.Fatalf("the old file changed after a failed write:\n%s", after)
	}
	if tmps, _ := filepath.Glob(filepath.Join(dir, checkpointTempGlob)); len(tmps) != 0 {
		t.Fatalf("temp files left behind: %v", tmps)
	}
	if s := c.Status(); s.State != CheckpointStateFailing || s.ConsecutiveFailures == 0 || !s.Pending {
		t.Fatalf("status %+v, want a failing, pending store", s)
	}
	// Readers keep running from memory.
	if cp, _, _ := c.Get(ReaderDashboardIngest, srcAccess); cp.Offset != 200 {
		t.Fatalf("memory offset %d, want 200", cp.Offset)
	}

	failRename.Store(false)
	flush(t, c)
	if off, _ := offsetIn(readCheckpointFile(t, c.Path()), ReaderDashboardIngest, srcAccess); off != 200 {
		t.Fatalf("file offset %d after recovery, want 200", off)
	}
	if s := c.Status(); s.State != CheckpointStateOK || s.Pending || s.LastFlushAt == nil {
		t.Fatalf("status %+v after recovery", s)
	}
}

// TestCheckpointWriteRetriesWithBackoff makes writes fail, then checks the
// writer keeps retrying on its own and succeeds once the disk recovers.
func TestCheckpointWriteRetriesWithBackoff(t *testing.T) {
	var fail atomic.Bool
	var writes atomic.Int32
	c := openStore(t, CheckpointOptions{Dir: t.TempDir(), FlushInterval: 10 * time.Millisecond,
		rename: func(a, b string) error {
			if fail.Load() {
				return errors.New("injected: disk full")
			}
			return os.Rename(a, b)
		},
		afterWrite: func(_ map[checkpointKey]Checkpoint, err error) {
			if err == nil {
				writes.Add(1)
			}
		}})
	fail.Store(true)
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 5, 1); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.Status().ConsecutiveFailures < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("writer did not retry: %+v", c.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	fail.Store(false)
	deadline = time.Now().Add(30 * time.Second)
	for writes.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("writer did not recover: %+v", c.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s := c.Status(); s.State != CheckpointStateOK || s.Pending {
		t.Fatalf("status %+v after recovery", s)
	}
}

// TestCheckpointWritesCoalesced commits many times within one interval and
// checks the writer wrote at most once per interval.
func TestCheckpointWritesCoalesced(t *testing.T) {
	var writes atomic.Int32
	interval := 300 * time.Millisecond
	c := openStore(t, CheckpointOptions{Dir: t.TempDir(), FlushInterval: interval,
		afterWrite: func(map[checkpointKey]Checkpoint, error) { writes.Add(1) }})
	start := time.Now()
	for i := range 1000 {
		if err := c.Commit(ReaderDashboardIngest, srcAccess, int64(i+1), 1); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) > interval/2 {
		t.Skip("commits took longer than half an interval on this host")
	}
	// The first commit after a quiet spell is written at once; the rest of
	// the burst waits for the next interval.
	time.Sleep(interval / 2)
	if n := writes.Load(); n > 1 {
		t.Fatalf("%d writes within half an interval of 1000 commits, want at most 1", n)
	}
	time.Sleep(interval * 2)
	if n := writes.Load(); n < 1 || n > 2 {
		t.Fatalf("%d writes for 1000 commits in one burst, want 1 or 2", n)
	}
	if off, _ := offsetIn(readCheckpointFile(t, c.Path()), ReaderDashboardIngest, srcAccess); off != 1000 {
		t.Fatalf("file offset %d, want 1000", off)
	}
}

// TestFlushOnShutdown commits with an interval far longer than the test and
// checks Close writes it at once.
func TestFlushOnShutdown(t *testing.T) {
	dir := t.TempDir()
	c, err := OpenCheckpoints(CheckpointOptions{Dir: dir, FlushInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 777, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.Path()); !os.IsNotExist(err) {
		t.Fatalf("file written before the interval: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("flush on close took %v", time.Since(start))
	if off, ok := offsetIn(readCheckpointFile(t, c.Path()), ReaderDashboardIngest, srcAccess); !ok || off != 777 {
		t.Fatalf("file offset %d (present %v), want 777", off, ok)
	}
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 800, 1); !errors.Is(err, ErrCheckpointsClosed) {
		t.Fatalf("Commit after Close: %v, want ErrCheckpointsClosed", err)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// The lock is released: the directory opens again.
	openStore(t, CheckpointOptions{Dir: dir})
}

// TestCheckpointSurvivesRestart writes several readers and generations,
// restarts and checks everything came back, then checks the no-backwards
// rule and that a new generation starts fresh.
func TestCheckpointSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	gen2 := srcAccess
	gen2.Generation, gen2.Inode = 2, 1003
	c, err := OpenCheckpoints(CheckpointOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		reader string
		src    Source
		off, n int64
	}{
		{ReaderDashboardIngest, srcAccess, 8192, 40},
		{ReaderDashboardIngest, srcError, 512, 3},
		{ReaderDashboardIngest, gen2, 64, 1},
		{"cli-tail", srcAccess, 1024, 5},
	} {
		if err := c.Commit(step.reader, step.src, step.off, step.n); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := readCheckpointFile(t, filepath.Join(dir, CheckpointFileName))
	if f.Version != CheckpointFormatVersion || len(f.Checkpoints) != 4 {
		t.Fatalf("file %+v", f)
	}

	c2 := openStore(t, CheckpointOptions{Dir: dir})
	list, err := c2.List(ReaderDashboardIngest)
	if err != nil || len(list) != 3 {
		t.Fatalf("List: %v %v", list, err)
	}
	if cp, ok, _ := c2.Get(ReaderDashboardIngest, srcAccess); !ok || cp.Offset != 8192 || cp.Records != 40 || cp.Updated.IsZero() {
		t.Fatalf("reloaded %+v", cp)
	}
	if err := c2.Commit(ReaderDashboardIngest, srcAccess, 100, 1); !errors.Is(err, ErrOffsetBackwards) {
		t.Fatalf("backwards commit: %v, want ErrOffsetBackwards", err)
	}
	gen3 := gen2
	gen3.Generation = 3
	if err := c2.Commit(ReaderDashboardIngest, gen3, 10, 1); err != nil {
		t.Fatalf("a new generation must start at its own offset: %v", err)
	}
	if err := c2.Forget(ReaderDashboardIngest, srcAccess); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c2.Get(ReaderDashboardIngest, srcAccess); ok {
		t.Fatal("Forget kept the checkpoint")
	}
}

func TestCommitRejectsBadInput(t *testing.T) {
	c := openStore(t, CheckpointOptions{Dir: t.TempDir()})
	for _, reader := range []string{"", "Upper", "has space", "-lead", strings.Repeat("a", 65), "../x"} {
		if err := c.Commit(reader, srcAccess, 1, 1); !errors.Is(err, ErrInvalidReader) {
			t.Errorf("reader %q: %v, want ErrInvalidReader", reader, err)
		}
	}
	if err := c.Commit(ReaderDashboardIngest, srcAccess, -1, 0); err == nil {
		t.Error("negative offset accepted")
	}
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 1, -1); err == nil {
		t.Error("negative count accepted")
	}
}

func TestCheckpointLockedByAnotherOpen(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("no flock on this system")
	}
	dir := t.TempDir()
	openStore(t, CheckpointOptions{Dir: dir})
	if _, err := OpenCheckpoints(CheckpointOptions{Dir: dir}); !errors.Is(err, ErrCheckpointLocked) {
		t.Fatalf("second open: %v, want ErrCheckpointLocked", err)
	}
}

// TestCorruptCheckpointNotOverwritten opens files that are not valid
// checkpoints. Each is left byte for byte, the store reports
// checkpoint_corrupt, and no reader can read or commit progress.
func TestCorruptCheckpointNotOverwritten(t *testing.T) {
	cases := map[string]string{
		"garbage":         "{not json",
		"empty":           "",
		"unknown version": `{"version":99,"checkpoints":[]}`,
		"no version":      `{"checkpoints":[]}`,
		"unknown field":   `{"version":1,"checkpoints":[],"extra":true}`,
		"v3 position map": `{"/var/log/traefik/access.log":42}`,
		"bad reader":      `{"version":1,"checkpoints":[{"reader":"BAD","source":{},"offset":1,"records":1,"updated":"2026-01-01T00:00:00Z"}]}`,
		"negative offset": `{"version":1,"checkpoints":[{"reader":"dashboard-ingest","source":{},"offset":-5,"records":1,"updated":"2026-01-01T00:00:00Z"}]}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, CheckpointFileName)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := OpenCheckpoints(CheckpointOptions{Dir: dir, FlushInterval: time.Millisecond})
			if err != nil {
				t.Fatalf("a corrupt file must not stop the agent: %v", err)
			}
			if s := c.Status(); s.State != CheckpointStateCorrupt {
				t.Errorf("status %+v, want %s", s, CheckpointStateCorrupt)
			}
			if err := c.Commit(ReaderDashboardIngest, srcAccess, 10, 1); !errors.Is(err, ErrCheckpointCorrupt) {
				t.Errorf("Commit: %v, want ErrCheckpointCorrupt", err)
			}
			if _, _, err := c.Get(ReaderDashboardIngest, srcAccess); !errors.Is(err, ErrCheckpointCorrupt) {
				t.Errorf("Get: %v, want ErrCheckpointCorrupt", err)
			}
			if err := c.Forget(ReaderDashboardIngest, srcAccess); !errors.Is(err, ErrCheckpointCorrupt) {
				t.Errorf("Forget: %v, want ErrCheckpointCorrupt", err)
			}
			time.Sleep(20 * time.Millisecond)
			if err := c.Close(context.Background()); err != nil {
				t.Errorf("Close: %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != content { //nolint:gosec // test file
				t.Fatalf("the corrupt file was changed to %q", got)
			}
		})
	}
}

// TestSlowDiskDoesNotBlockReaders holds every write for two seconds and
// checks commits and reads still return at once.
func TestSlowDiskDoesNotBlockReaders(t *testing.T) {
	writing := make(chan struct{}, 1)
	c := openStore(t, CheckpointOptions{Dir: t.TempDir(), FlushInterval: time.Millisecond, beforeWrite: func() {
		select {
		case writing <- struct{}{}:
		default:
		}
		time.Sleep(2 * time.Second)
	}})
	if err := c.Commit(ReaderDashboardIngest, srcAccess, 1, 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-writing:
	case <-time.After(5 * time.Second):
		t.Fatal("the writer never started")
	}
	start := time.Now()
	var slowest time.Duration
	for i := range 500 {
		t0 := time.Now()
		if err := c.Commit(ReaderDashboardIngest, srcAccess, int64(i+2), 1); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Get(ReaderDashboardIngest, srcAccess); err != nil {
			t.Fatal(err)
		}
		_ = c.Status()
		slowest = max(slowest, time.Since(t0))
	}
	total := time.Since(start)
	t.Logf("500 commits and reads during a 2s write: total %v, slowest %v", total, slowest)
	if total > time.Second || slowest > 200*time.Millisecond {
		t.Fatalf("readers waited on the disk: total %v, slowest %v", total, slowest)
	}
}

// TestCheckpointInV4DirOnly starts the agent's state next to a v3 position
// file and checks that, apart from the v4 state directory, no file under
// the data root or the log directory was created or changed.
func TestCheckpointInV4DirOnly(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	logDir := filepath.Join(root, "logs")
	for _, d := range []string{data, logDir} {
		if err := os.MkdirAll(d, 0o755); err != nil { //nolint:gosec // fixture
			t.Fatal(err)
		}
	}
	legacy := filepath.Join(data, ".position")
	if err := os.WriteFile(legacy, []byte(`{"/logs/access.log":42}`), 0o644); err != nil { //nolint:gosec // v3 fixture mode
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "access.log"), []byte("{}\n"), 0o644); err != nil { //nolint:gosec // fixture
		t.Fatal(err)
	}
	t.Setenv("POSITION_FILE", legacy)
	t.Setenv(statedir.SettingStateDir, "")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_ACCESS_PATH", filepath.Join(logDir, "access.log"))
	t.Setenv("TRAEFIK_LOG_DASHBOARD_ERROR_PATH", filepath.Join(logDir, "traefik.log"))
	cfg := config.Load()
	before := treeManifest(t, root)

	st, err := statedir.Open(context.Background(), statedir.ForConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	sm, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.Checkpoints().Commit(ReaderDashboardIngest, srcAccess, 3, 1); err != nil {
		t.Fatal(err)
	}
	sm.SetFilePosition(cfg.AccessPath, 3)
	if err := sm.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sm.Checkpoints().Path() != cfg.CheckpointFile {
		t.Fatalf("checkpoints at %s, config says %s", sm.Checkpoints().Path(), cfg.CheckpointFile)
	}

	after := treeManifest(t, root)
	inside := func(p string) bool { return p == st.Dir || strings.HasPrefix(p, st.Dir+string(filepath.Separator)) }
	for p, h := range after {
		// The state dir's parents are new directories on the way to it.
		if before[p] != h && !inside(p) && !isParentOf(p, st.Dir) {
			t.Errorf("changed outside the v4 state dir: %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("removed: %s", p)
		}
	}
	if _, err := os.Stat(filepath.Join(st.Dir, CheckpointFileName)); err != nil {
		t.Errorf("checkpoint file not in the v4 state dir: %v", err)
	}
}

func isParentOf(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

// treeManifest maps every path under root to its mode, size, content hash
// and modification time. Directories record only their mode.
func treeManifest(t *testing.T, root string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			m[p] = fi.Mode().String()
			return nil
		}
		b, err := os.ReadFile(p) //nolint:gosec // test tree
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m[p] = fmt.Sprintf("%s %d %s %d", fi.Mode(), fi.Size(), hex.EncodeToString(sum[:]), fi.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestReadOnlyLogsHonored reads a 0444 log in a 0555 directory through the
// agent's readers and commits progress for it, then checks the log, its
// directory and its mode are unchanged. It also checks that the log reading
// package opens files only for reading. As root the kernel does not enforce
// the modes; the non-root run on Kiri is part of the final review.
func TestReadOnlyLogsHonored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	if os.Geteuid() == 0 {
		t.Log("running as root: the kernel does not enforce 0444/0555 here; the file checks still run")
	}
	logDir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(logDir, 0o755); err != nil { //nolint:gosec // fixture
		t.Fatal(err)
	}
	logPath := filepath.Join(logDir, "access.log")
	line := `{"ClientHost":"10.0.0.1","DownstreamStatus":200,"RequestMethod":"GET","RequestPath":"/","StartUTC":"2026-12-23T00:00:00Z"}`
	if err := os.WriteFile(logPath, []byte(line+"\n"+line+"\n"), 0o444); err != nil { //nolint:gosec // read-only fixture
		t.Fatal(err)
	}
	if err := os.Chmod(logDir, 0o555); err != nil { //nolint:gosec // read-only fixture
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logDir, 0o755) }) //nolint:gosec // let TempDir clean up
	before := treeManifest(t, logDir)

	c := openStore(t, CheckpointOptions{Dir: t.TempDir(), FlushInterval: time.Millisecond})
	res, err := logs.GetLogsWithLimit(logPath, []logs.Position{{Position: 0}}, false, false, 10)
	if err != nil || len(res.Logs) != 2 || len(res.Positions) != 1 {
		t.Fatalf("GetLogsWithLimit: %d logs, %v", len(res.Logs), err)
	}
	if err := c.Commit(ReaderDashboardIngest, Source{Path: logPath, Generation: 1}, res.Positions[0].Position, int64(len(res.Logs))); err != nil {
		t.Fatal(err)
	}
	streamed, next, err := logs.StreamFromPosition(context.Background(), logPath, 0, 10, 1<<20)
	if err != nil || len(streamed) != 2 || next != res.Positions[0].Position {
		t.Fatalf("StreamFromPosition: %d logs to %d, %v", len(streamed), next, err)
	}
	if _, err := logs.GetLogsWithLimit(logPath, []logs.Position{{Position: -1}}, false, false, 1); err != nil {
		t.Fatalf("tail: %v", err)
	}
	flush(t, c)

	if after := treeManifest(t, logDir); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the read-only log directory changed:\nbefore %v\nafter  %v", before, after)
	}

	// The log package opens files only with os.Open (read-only).
	writeCall := regexp.MustCompile(`os\.(OpenFile|Create|CreateTemp|WriteFile|Truncate|Chmod|Chown|Remove|RemoveAll|Rename|Mkdir|MkdirAll)\(|O_(WRONLY|RDWR|APPEND|CREATE|TRUNC)`)
	files, _ := filepath.Glob(filepath.Join("..", "..", "pkg", "logs", "*.go"))
	if len(files) == 0 {
		t.Fatal("log package sources not found")
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f) //nolint:gosec // repository source
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range strings.Split(string(b), "\n") {
			if writeCall.MatchString(l) {
				t.Errorf("%s:%d writes or changes files: %s", f, i+1, strings.TrimSpace(l))
			}
		}
	}
}

// crashEnv names the variable that turns this test binary into the crash
// helper.
const crashEnv = "TLD_CHECKPOINT_CRASH_DIR"

// TestCrashHelperProcess is the child of TestCrashBeforeFlush. It commits
// one record per millisecond and prints each commit and each durable write
// with its time, until it is killed.
func TestCrashHelperProcess(t *testing.T) {
	dir := os.Getenv(crashEnv)
	if dir == "" {
		t.Skip("helper for TestCrashBeforeFlushReplaysAtMostOneInterval")
	}
	interval, _ := strconv.Atoi(os.Getenv("TLD_CHECKPOINT_CRASH_INTERVAL_MS"))
	var mu sync.Mutex
	out := bufio.NewWriter(os.Stdout)
	emit := func(kind string, off int64) {
		mu.Lock()
		_, _ = fmt.Fprintf(out, "%s %d %d\n", kind, off, time.Now().UnixNano())
		_ = out.Flush()
		mu.Unlock()
	}
	c, err := OpenCheckpoints(CheckpointOptions{Dir: dir, FlushInterval: time.Duration(interval) * time.Millisecond,
		afterWrite: func(snap map[checkpointKey]Checkpoint, err error) {
			if err == nil {
				emit("flushed", snap[checkpointKey{ReaderDashboardIngest, srcAccess}].Offset)
			}
		}})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(3)
	}
	for i := int64(1); ; i++ {
		if err := c.Commit(ReaderDashboardIngest, srcAccess, i*100, 1); err != nil {
			fmt.Println("error", err)
			os.Exit(3)
		}
		emit("commit", i*100)
		time.Sleep(time.Millisecond)
	}
}

// TestCrashBeforeFlushReplaysAtMostOneInterval kills a committing process
// with SIGKILL late in a flush interval. The file must hold an offset the process committed (never a
// skip), at least the last write it reported as durable, and the records
// after it (the replay on restart) must all have been committed within
// about one flush interval of the kill.
func TestCrashBeforeFlushReplaysAtMostOneInterval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs SIGKILL")
	}
	const intervalMS = 50
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashHelperProcess$", "-test.count=1") //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), crashEnv+"="+dir, "TLD_CHECKPOINT_CRASH_INTERVAL_MS="+strconv.Itoa(intervalMS))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	type event struct {
		off int64
		at  time.Time
	}
	var commits []event
	var lastFlushed int64
	flushes := 0
	var killedAt, fifthAt time.Time
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		var kind string
		var off, ns int64
		if _, err := fmt.Sscanf(sc.Text(), "%s %d %d", &kind, &off, &ns); err != nil {
			continue
		}
		at := time.Unix(0, ns)
		switch kind {
		case "commit":
			commits = append(commits, event{off, at})
		case "flushed":
			lastFlushed = off
			flushes++
			if flushes == 5 {
				fifthAt = at
			}
		}
		// Kill late in the interval after the fifth write, just before the
		// next one is due: close to the worst case for replay.
		if killedAt.IsZero() && kind == "commit" && !fifthAt.IsZero() && at.Sub(fifthAt) >= intervalMS*time.Millisecond*8/10 {
			killedAt = time.Now()
			_ = cmd.Process.Kill()
		}
	}
	_ = cmd.Wait()
	if killedAt.IsZero() {
		t.Fatalf("the helper ended before five writes; %d commits", len(commits))
	}

	f := readCheckpointFile(t, filepath.Join(dir, CheckpointFileName))
	durable, ok := offsetIn(f, ReaderDashboardIngest, srcAccess)
	if !ok || len(commits) == 0 {
		t.Fatalf("no checkpoint after the crash: %+v", f)
	}
	last := commits[len(commits)-1].off
	if durable > last {
		t.Fatalf("skip: the file holds %d, beyond the last commit %d", durable, last)
	}
	if durable < lastFlushed {
		t.Fatalf("the file holds %d, behind the write reported durable at %d", durable, lastFlushed)
	}
	replay := (last - durable) / 100
	var firstReplayed time.Time
	for _, e := range commits {
		if e.off > durable {
			firstReplayed = e.at
			break
		}
	}
	window := time.Duration(0)
	if !firstReplayed.IsZero() {
		window = killedAt.Sub(firstReplayed)
	}
	t.Logf("crash replay: %d records committed in the last %v before SIGKILL (flush interval %dms, %d commits, %d writes seen)",
		replay, window.Round(time.Millisecond), intervalMS, len(commits), flushes)
	// One interval, plus the time of one write and scheduling slack under -race.
	if limit := intervalMS*time.Millisecond + 500*time.Millisecond; window > limit {
		t.Fatalf("replay window %v exceeds one flush interval plus slack (%v)", window, limit)
	}
	// A restart removes a leftover temp file and loads the durable offset.
	c := openStore(t, CheckpointOptions{Dir: dir})
	if cp, _, _ := c.Get(ReaderDashboardIngest, srcAccess); cp.Offset != durable {
		t.Fatalf("restart loaded %d, want %d", cp.Offset, durable)
	}
	if tmps, _ := filepath.Glob(filepath.Join(dir, checkpointTempGlob)); len(tmps) != 0 {
		t.Errorf("temp files left after restart: %v", tmps)
	}
}

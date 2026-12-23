package ingest_test

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest/ingesttest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
)

const killRecords = 10000

var (
	crashOnce sync.Once
	crashBin  string
	crashErr  error
)

// crashtest builds the crash-test helper once per test binary.
func crashtest(t *testing.T) string {
	t.Helper()
	crashOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tld-crashtest-")
		if err != nil {
			crashErr = err
			return
		}
		crashBin = filepath.Join(dir, "crashtest")
		out, err := exec.Command("go", "build", "-o", crashBin, "./crashtest").CombinedOutput()
		if err != nil {
			crashErr = &buildError{out: string(out), err: err}
		}
	})
	if crashErr != nil {
		t.Fatal(crashErr)
	}
	return crashBin
}

type buildError struct {
	out string
	err error
}

func (e *buildError) Error() string { return "build crashtest: " + e.err.Error() + "\n" + e.out }

func TestMain(m *testing.M) {
	code := m.Run()
	if crashBin != "" {
		_ = os.RemoveAll(filepath.Dir(crashBin))
	}
	os.Exit(code)
}

// runCrashtest runs the helper on loc. With crash set it waits for the
// crash point and kills the process with SIGKILL; otherwise it waits for
// it to finish. It returns the helper's last output line.
func runCrashtest(t *testing.T, loc location, crash string) string {
	t.Helper()
	args := []string{"-engine", loc.engine, "-dir", loc.dir, "-records", "10000"}
	if loc.schema != "" {
		args = append(args, "-schema", loc.schema)
	}
	if crash != "" {
		args = append(args, "-crash", crash, "-batch", "3")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, crashtest(t), args...)
	if loc.engine == "postgres" {
		cmd.Env = append(os.Environ(), pgtest.DSNVar+"="+pgtest.DSN(t))
	}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	last := ""
	for sc.Scan() {
		last = sc.Text()
		if crash != "" && strings.HasPrefix(last, "CRASHPOINT ") {
			if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	err = cmd.Wait()
	switch {
	case crash != "" && !strings.HasPrefix(last, "CRASHPOINT "):
		t.Fatalf("crashtest -crash %s ended before its crash point: %v, last line %q", crash, err, last)
	case crash == "" && (err != nil || !strings.HasPrefix(last, "DONE ")):
		t.Fatalf("crashtest after the crash: %v, last line %q", err, last)
	}
	return last
}

// killTest kills the helper at the crash point, runs it again to the end
// and checks that the sink saw every record exactly once.
func killTest(t *testing.T, crash string) {
	each(t, func(t *testing.T, loc location) {
		point := runCrashtest(t, loc, crash)
		done := runCrashtest(t, loc, "")
		t.Logf("%s: %s; restart: %s", loc.engine, point, done)
		s := loc.open(t)
		defer func() { _ = s.Close() }()
		total, err := ingesttest.Check(context.Background(), s.Ingest(), "agent-crash", killRecords)
		if err != nil {
			t.Fatal(err)
		}
		gaps, err := s.Ingest().Gaps(context.Background(), "agent-crash")
		if err != nil || len(gaps) != 0 {
			t.Fatalf("gaps = %+v, %v", gaps, err)
		}
		t.Logf("%s: sink total %d", loc.engine, total)
	})
}

// A process killed with SIGKILL inside the batch's transaction, after the
// sink wrote and before the commit, replays the batch on restart.
func TestKillBeforeCommitReplays(t *testing.T) { killTest(t, "before") }

// A process killed right after the commit, before it moved on, does not
// apply the committed batch again on restart.
func TestKillAfterCommitNoDuplicate(t *testing.T) { killTest(t, "after") }

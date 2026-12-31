//go:build integration

package model

// Runs the CLI's fetch against a real candidate agent built from this
// worktree (T15.3). Run with:
//
//	go test -race -count=1 -tags integration -run "Checkpoint|Integration" ./internal/model/...

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// candidateAgent is a running agent built from ../agent.
type candidateAgent struct {
	url        string
	accessLog  string
	stateDir   string
	readToken  string
	streamTok  string
	checkpoint string
}

func buildAgent(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "tld-agent")
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "./cmd/agent")
	cmd.Dir = filepath.Join("..", "..", "..", "agent")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the candidate agent: %v\n%s", err, out)
	}
	return bin
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func sum(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// accessLine is one Traefik JSON access record numbered n.
func accessLine(n int, at time.Time) string {
	return fmt.Sprintf(`{"ClientHost":"192.0.2.%d","DownstreamStatus":200,"Duration":%d,"RequestMethod":"GET","RequestHost":"app.example.test","RequestPath":"/n/%d","RouterName":"rt@docker","ServiceName":"svc@docker","entryPointName":"web","StartUTC":"%s"}`+"\n",
		n%250+1, (n%50+1)*1_000_000, n, at.UTC().Format(time.RFC3339Nano))
}

func startAgent(t *testing.T, records int) *candidateAgent {
	t.Helper()
	bin := buildAgent(t)
	dir := t.TempDir()
	a := &candidateAgent{
		accessLog: filepath.Join(dir, "logs", "access.log"),
		stateDir:  filepath.Join(dir, "state"),
		readToken: "cli-read-secret-0123456789abcdef",
		streamTok: "other-reader-secret-0123456789ab",
	}
	a.checkpoint = filepath.Join(a.stateDir, "checkpoints.json")
	if err := os.MkdirAll(filepath.Dir(a.accessLog), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	start := time.Now().Add(-2 * time.Hour)
	for i := 1; i <= records; i++ {
		b.WriteString(accessLine(i, start.Add(time.Duration(i)*time.Second)))
	}
	if err := os.WriteFile(a.accessLog, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	errorLog := filepath.Join(dir, "logs", "traefik.log")
	if err := os.WriteFile(errorLog, []byte(`{"level":"error","time":"`+start.UTC().Format(time.RFC3339)+`","message":"synthetic error"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tokens := filepath.Join(dir, "tokens")
	if err := os.WriteFile(tokens, []byte("cli-read read "+sum(a.readToken)+"\nother-reader stream "+sum(a.streamTok)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	a.url = fmt.Sprintf("http://127.0.0.1:%d", port)

	cmd := exec.Command(bin)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR=127.0.0.1:%d", port),
		"TRAEFIK_LOG_DASHBOARD_ACCESS_PATH="+a.accessLog,
		"TRAEFIK_LOG_DASHBOARD_ERROR_PATH="+errorLog,
		"TRAEFIK_LOG_DASHBOARD_STATE_DIR="+a.stateDir,
		"POSITION_FILE="+filepath.Join(dir, "legacy", ".position"),
		"TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE="+tokens,
		"TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL=100ms",
		"TRAEFIK_LOG_DASHBOARD_POLL_INTERVAL=100ms",
		"TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING=true",
		"RATE_LIMIT_RPM=100000",
	)
	logFile, err := os.Create(filepath.Join(dir, "agent.out"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = logFile.Close()
		if t.Failed() {
			out, _ := os.ReadFile(logFile.Name())
			t.Logf("agent output:\n%s", out)
		}
	})
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get(a.url + "/api/v1/health/live")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return a
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent did not start: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (a *candidateAgent) get(t *testing.T, path, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, a.url+path, nil)
	req.Header.Set("X-Agent-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (a *candidateAgent) append(t *testing.T, from, n int) {
	t.Helper()
	f, err := os.OpenFile(a.accessLog, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for i := from; i < from+n; i++ {
		if _, err := f.WriteString(accessLine(i, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
}

// commitOtherReader opens a durable stream for the named reader "other",
// lets it receive appended records and a checkpoint after them, and closes
// it, so the agent holds a checkpoint for another reader.
func (a *candidateAgent) commitOtherReader(t *testing.T, next int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.url+"/api/v1/logs/stream?reader=other", nil)
	req.Header.Set("X-Agent-Token", a.streamTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream for the other reader: %d %s", resp.StatusCode, b)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	appended, sawRecord := false, false
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "event: ") {
			continue
		}
		ev := strings.TrimPrefix(line, "event: ")
		switch {
		case ev == "checkpoint" && !appended:
			a.append(t, next, 2)
			appended = true
		case ev == "checkpoint" && sawRecord:
			cancel()
			a.waitForOtherCheckpoint(t)
			return
		case appended && ev != "checkpoint" && ev != "heartbeat":
			sawRecord = true
		}
	}
	t.Fatalf("stream ended before a checkpoint after records: %v", sc.Err())
}

// waitForOtherCheckpoint waits until the agent has written the other
// reader's checkpoint at the end of the access log and no checkpoint write
// is still in progress. The reader's first checkpoint (before the appended
// records) is flushed too, so a file that merely names the reader does not
// show that the agent is done writing: the commit after the appended
// records can still be on its way to disk.
func (a *candidateAgent) waitForOtherCheckpoint(t *testing.T) {
	t.Helper()
	info, err := os.Stat(a.accessLog)
	if err != nil {
		t.Fatal(err)
	}
	end := info.Size()
	var last string
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		temps, _ := filepath.Glob(filepath.Join(a.stateDir, "checkpoints-*.tmp"))
		b, err := os.ReadFile(a.checkpoint)
		if err == nil {
			last = string(b)
			var f struct {
				Checkpoints []struct {
					Reader string `json:"reader"`
					Offset int64  `json:"offset"`
				} `json:"checkpoints"`
			}
			if json.Unmarshal(b, &f) == nil && len(temps) == 0 {
				for _, cp := range f.Checkpoints {
					if cp.Reader == "other" && cp.Offset == end {
						return
					}
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the other reader's checkpoint never reached offset %d; last file:\n%s", end, last)
}

// stateSnapshot reads every file in the agent's state directory.
func stateSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".lock") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = fmt.Sprintf("%s@%s", b, info.ModTime().UTC().Format(time.RFC3339Nano))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func agentModel(t *testing.T, a *candidateAgent, maxLogs int) Model {
	t.Helper()
	cfg := testConfig(a.url)
	cfg.AuthToken = a.readToken
	cfg.MaxLogs = maxLogs
	cfg.RequestTimeout = 5 * time.Second
	return NewModel(cfg)
}

// TestCLIDoesNotMoveAgentCheckpoint: 20 CLI polls leave the agent's
// checkpoints and another reader's tracked position as they were.
func TestCLIDoesNotMoveAgentCheckpoint(t *testing.T) {
	a := startAgent(t, 200)

	// Another reader with a durable checkpoint (a named stream).
	a.commitOtherReader(t, 201)

	// A v3 reader with a tracked position: its read moves it to the end.
	if code, body := a.get(t, "/api/logs/access?lines=5", a.readToken); code != http.StatusOK {
		t.Fatalf("v3 reader: %d %s", code, body)
	}
	before := stateSnapshot(t, a.stateDir)
	if len(before) == 0 {
		t.Fatal("the agent's state directory holds no checkpoint")
	}

	m := agentModel(t, a, 1000)
	for i := 1; i <= 20; i++ {
		msg, ok := fetch(t, m).(dataMsg)
		if !ok {
			t.Fatalf("poll %d did not return data", i)
		}
		if len(msg.accessLogs) != 202 || len(msg.errorLogs) != 1 {
			t.Fatalf("poll %d: %d access and %d error records, want 202 and 1", i, len(msg.accessLogs), len(msg.errorLogs))
		}
		m, _ = step(t, m, msg)
	}
	time.Sleep(300 * time.Millisecond) // past the checkpoint flush interval

	after := stateSnapshot(t, a.stateDir)
	if fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("agent state changed during CLI polls:\nbefore %v\nafter  %v", before, after)
	}

	// The v3 reader's position did not move: it gets exactly the records
	// appended since its read, not a tail.
	a.append(t, 300, 3)
	code, body := a.get(t, "/api/logs/access?lines=50", a.readToken)
	if code != http.StatusOK || strings.Count(body, `"RequestPath"`) != 3 {
		t.Errorf("v3 reader after CLI polls: %d, %d records, want the 3 new ones", code, strings.Count(body, `"RequestPath"`))
	}
	if m.systemStats != nil || !m.systemDenied {
		t.Error("a read-only token should drop the system card after the 403")
	}
}

// TestIntegrationNoDuplicateCounts: 1,000 numbered records polled 10 times
// give a requests card total of 1,000 each time.
func TestIntegrationNoDuplicateCounts(t *testing.T) {
	a := startAgent(t, 1000)
	m := agentModel(t, a, 2000)
	for i := 1; i <= 10; i++ {
		msg, ok := fetch(t, m).(dataMsg)
		if !ok {
			t.Fatalf("poll %d failed", i)
		}
		if msg.metrics.TotalRequests != 1000 || msg.metrics.Status2xx != 1000 {
			t.Fatalf("poll %d: total %d, 2xx %d; want 1000", i, msg.metrics.TotalRequests, msg.metrics.Status2xx)
		}
		seen := map[string]bool{}
		for _, l := range msg.accessLogs {
			if seen[l.RequestPath] {
				t.Fatalf("poll %d: %s counted twice", i, l.RequestPath)
			}
			seen[l.RequestPath] = true
		}
		m, _ = step(t, m, msg)
	}
}

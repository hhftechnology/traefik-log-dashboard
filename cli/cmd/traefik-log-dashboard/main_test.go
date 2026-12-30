package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/model"
)

// cleanEnv clears every variable the CLI reads.
func cleanEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"AGENT_URL", "AGENT_TOKEN", "AGENT_TOKEN_FILE", "AGENT_PROXY_USER",
		"AGENT_PROXY_PASSWORD_FILE", "REQUEST_TIMEOUT", "REFRESH_INTERVAL", "MAX_LOGS", "DEMO_MODE", "SYSTEM_MONITORING",
		"ACCESS_LOG_PATH", "ERROR_LOG_PATH"} {
		t.Setenv(k, "")
	}
}

// testAgent serves a v4 agent whose status reports apiVersion. It counts
// requests and records the last token it saw.
type testAgent struct {
	*httptest.Server
	requests atomic.Int32
	token    atomic.Value
}

func newAgent(t *testing.T, apiVersion string) *testAgent {
	t.Helper()
	a := &testAgent{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health/live", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"status":"ok"}`) })
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		a.token.Store(r.Header.Get(agentclient.TokenHeader))
		_, _ = io.WriteString(w, `{"version":"4.9.0","apiVersion":"`+apiVersion+`"}`)
	})
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(a.Close)
	return a
}

// noTUI fails the test if the UI would start.
func noTUI(t *testing.T) func(model.Model) (model.Model, error) {
	return func(m model.Model) (model.Model, error) {
		t.Error("the UI started")
		return m, nil
	}
}

// startedTUI records that the UI would start and returns at once.
func startedTUI(started *bool) func(model.Model) (model.Model, error) {
	return func(m model.Model) (model.Model, error) {
		*started = true
		return m, nil
	}
}

func writeSecret(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestHandshakeRejectsIncompatibleMajorExitsTwo: exit status 2 and one
// line naming both API versions; the UI never starts.
func TestHandshakeRejectsIncompatibleMajorExitsTwo(t *testing.T) {
	cleanEnv(t)
	agent := newAgent(t, "2.0.0")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--url", agent.URL}, &stdout, &stderr, noTUI(t))
	if code != 2 {
		t.Errorf("exit status %d, want 2", code)
	}
	out := strings.TrimSuffix(stderr.String(), "\n")
	if strings.Contains(out, "\n") || !strings.Contains(out, "2.0.0") || !strings.Contains(out, agentclient.SupportedAPIRange) {
		t.Errorf("stderr %q: want one line naming 2.0.0 and %s", stderr.String(), agentclient.SupportedAPIRange)
	}
	t.Logf("incompatible agent, exit %d: %s", code, out)
}

func TestHandshakeOutcomes(t *testing.T) {
	cleanEnv(t)

	t.Run("compatible", func(t *testing.T) {
		agent := newAgent(t, "1.0.0")
		var started bool
		var stderr bytes.Buffer
		code := run([]string{"--url", agent.URL}, io.Discard, &stderr, startedTUI(&started))
		if code != 0 || !started {
			t.Errorf("exit %d, UI started %v, stderr %q", code, started, stderr.String())
		}
		t.Logf("compatible agent: exit %d, UI started %v", code, started)
	})

	t.Run("unreachable starts in an error state", func(t *testing.T) {
		agent := httptest.NewServer(http.NotFoundHandler())
		url := agent.URL
		agent.Close()
		var started bool
		code := run([]string{"--url", url}, io.Discard, io.Discard, startedTUI(&started))
		if code != 0 || !started {
			t.Errorf("exit %d, UI started %v", code, started)
		}
		t.Logf("unreachable agent: exit %d, UI started %v (error state, r retries)", code, started)
	})

	t.Run("v3 agent", func(t *testing.T) {
		agent := httptest.NewServer(http.NotFoundHandler())
		defer agent.Close()
		var stderr bytes.Buffer
		if code := run([]string{"--url", agent.URL}, io.Discard, &stderr, noTUI(t)); code != 2 {
			t.Errorf("exit %d, want 2", code)
		}
		t.Logf("v3 agent: %s", strings.TrimSpace(stderr.String()))
	})

	t.Run("rejected token", func(t *testing.T) {
		agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == agentclient.LivePath {
				_, _ = io.WriteString(w, `{"status":"ok"}`)
				return
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}))
		defer agent.Close()
		t.Setenv("AGENT_TOKEN", "revoked-synthetic-token")
		var stderr bytes.Buffer
		code := run([]string{"--url", agent.URL}, io.Discard, &stderr, noTUI(t))
		if code != 2 || !strings.Contains(stderr.String(), "credential rejected") || strings.Contains(stderr.String(), "revoked-synthetic-token") {
			t.Errorf("exit %d, stderr %q", code, stderr.String())
		}
	})

	t.Run("demo mode skips the handshake", func(t *testing.T) {
		agent := newAgent(t, "2.0.0")
		var started bool
		if code := run([]string{"--url", agent.URL, "--demo"}, io.Discard, io.Discard, startedTUI(&started)); code != 0 || !started {
			t.Errorf("exit %d, started %v", code, started)
		}
		if agent.requests.Load() != 0 {
			t.Error("demo mode called the agent before the UI")
		}
	})
}

func TestTokenFile(t *testing.T) {
	cleanEnv(t)

	t.Run("flag", func(t *testing.T) {
		agent := newAgent(t, "1.0.0")
		path := writeSecret(t, "synthetic-file-token\n", 0o600)
		var started bool
		if code := run([]string{"--url", agent.URL, "--token-file", path}, io.Discard, io.Discard, startedTUI(&started)); code != 0 {
			t.Fatalf("exit %d", code)
		}
		if got := agent.token.Load(); got != "synthetic-file-token" {
			t.Errorf("agent got token %q", got)
		}
	})

	t.Run("environment", func(t *testing.T) {
		agent := newAgent(t, "1.0.0")
		t.Setenv("AGENT_TOKEN_FILE", writeSecret(t, "synthetic-env-file-token", 0o400))
		var started bool
		if code := run([]string{"--url", agent.URL}, io.Discard, io.Discard, startedTUI(&started)); code != 0 {
			t.Fatalf("exit %d", code)
		}
		if got := agent.token.Load(); got != "synthetic-env-file-token" {
			t.Errorf("agent got token %q", got)
		}
	})

	t.Run("readable by others", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("file modes are not checked on Windows")
		}
		path := writeSecret(t, "synthetic-token", 0o644)
		var stderr bytes.Buffer
		if code := run([]string{"--url", "http://127.0.0.1:1", "--token-file", path}, io.Discard, &stderr, noTUI(t)); code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "group or others") || strings.Contains(stderr.String(), "synthetic-token") {
			t.Errorf("stderr %q", stderr.String())
		}
	})

	t.Run("empty", func(t *testing.T) {
		var stderr bytes.Buffer
		if code := run([]string{"--url", "http://127.0.0.1:1", "--token-file", writeSecret(t, "\n", 0o600)}, io.Discard, &stderr, noTUI(t)); code != 1 {
			t.Errorf("exit %d, stderr %q", code, stderr.String())
		}
	})

	t.Run("both token and file", func(t *testing.T) {
		t.Setenv("AGENT_TOKEN", "synthetic-token")
		var stderr bytes.Buffer
		if code := run([]string{"--url", "http://127.0.0.1:1", "--token-file", writeSecret(t, "x", 0o600)}, io.Discard, &stderr, noTUI(t)); code != 1 {
			t.Errorf("exit %d, stderr %q", code, stderr.String())
		}
	})

	t.Run("no token flag", func(t *testing.T) {
		if code := run([]string{"--token", "synthetic-token"}, io.Discard, io.Discard, noTUI(t)); code != 1 {
			t.Errorf("--token accepted: exit %d", code)
		}
	})
}

func TestProxyCredentials(t *testing.T) {
	cleanEnv(t)
	var user, pass, token string
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ = r.BasicAuth()
		token = r.Header.Get(agentclient.TokenHeader)
		_, _ = io.WriteString(w, `{"status":"ok","apiVersion":"1.0.0"}`)
	}))
	defer agent.Close()
	t.Setenv("AGENT_TOKEN", "synthetic-agent-token")
	t.Setenv("AGENT_PROXY_USER", "proxy-user")
	t.Setenv("AGENT_PROXY_PASSWORD_FILE", writeSecret(t, "synthetic-proxy-pw", 0o600))
	var started bool
	if code := run([]string{"--url", agent.URL}, io.Discard, io.Discard, startedTUI(&started)); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if user != "proxy-user" || pass != "synthetic-proxy-pw" || token != "synthetic-agent-token" {
		t.Errorf("proxy %q/%q, token %q", user, pass, token)
	}

	t.Setenv("AGENT_PROXY_PASSWORD_FILE", "")
	if code := run([]string{"--url", agent.URL}, io.Discard, io.Discard, noTUI(t)); code != 1 {
		t.Errorf("proxy user without a password: exit %d", code)
	}
}

func TestRequestTimeoutBelowRefresh(t *testing.T) {
	cleanEnv(t)
	t.Setenv("REFRESH_INTERVAL", "2s")
	t.Setenv("REQUEST_TIMEOUT", "2s")
	var stderr bytes.Buffer
	if code := run([]string{"--url", "http://127.0.0.1:1"}, io.Discard, &stderr, noTUI(t)); code != 1 || !strings.Contains(stderr.String(), "below the refresh interval") {
		t.Errorf("exit %d, stderr %q", code, stderr.String())
	}
}

// TestCLIVersionFlag (#227): --version, the version subcommand and their
// --json form print the version and revision the build set with -ldflags at
// the buildinfo path the Makefile uses, and the agent API version this CLI
// speaks, without contacting an agent.
func TestCLIVersionFlag(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "github.com/hhftechnology/traefik-log-dashboard/cli/internal/buildinfo"
	for _, v := range []string{"version=$(VERSION)", "revision=$(REVISION)"} {
		if !strings.Contains(string(makefile), "BUILDINFO="+pkg+"\n") || !strings.Contains(string(makefile), "-X $(BUILDINFO)."+v) {
			t.Errorf("Makefile LDFLAGS do not set %s.%s", pkg, v)
		}
	}
	if strings.Contains(string(makefile), "BUILD_TIME") {
		t.Error("Makefile still embeds a build time")
	}

	const version, revision = "v9.9.9-test", "0123456789abcdef0123456789abcdef01234567"
	bin := filepath.Join(t.TempDir(), "tld")
	build := exec.Command("go", "build", "-o", bin,
		"-ldflags", "-X "+pkg+".version="+version+" -X "+pkg+".revision="+revision, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	text := "traefik-log-dashboard " + version + " (revision " + revision + ", API 1.0.0, "
	for _, args := range [][]string{{"--version"}, {"version"}, {"--version", "--url", "http://127.0.0.1:1"}} {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "AGENT_URL=http://127.0.0.1:1")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.HasPrefix(string(out), text) || strings.Count(string(out), "\n") != 1 {
			t.Errorf("%v printed %q, want one line starting %q", args, out, text)
		}
	}
	for _, args := range [][]string{{"--version", "--json"}, {"version", "--json"}} {
		out, err := exec.Command(bin, args...).Output()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var got map[string]string
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		if got["version"] != version || got["revision"] != revision || got["apiVersion"] != "1.0.0" || !strings.HasPrefix(got["goVersion"], "go") || len(got) != 4 {
			t.Errorf("%v = %v", args, got)
		}
	}
}

// TestNoStoreDependencies: the CLI builds without database/sql, any database
// driver, the server, the agent or the dashboard; it reads agent APIs only.
// database/sql/driver alone is allowed: go-colorful (through lipgloss) uses
// its Valuer interface and opens nothing.
func TestNoStoreDependencies(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./...")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	forbidden := []string{
		"modernc.org/sqlite", "github.com/mattn/go-sqlite3", "github.com/glebarez",
		"github.com/jackc/pgx", "github.com/lib/pq", "gorm.io",
		"github.com/hhftechnology/traefik-log-dashboard/server", "github.com/hhftechnology/traefik-log-dashboard/agent",
		"github.com/hhftechnology/traefik-log-dashboard/dashboard",
	}
	for _, dep := range strings.Fields(string(out)) {
		if dep == "database/sql" {
			t.Errorf("the CLI depends on %s", dep)
		}
		for _, f := range forbidden {
			if dep == f || strings.HasPrefix(dep, f+"/") {
				t.Errorf("the CLI depends on %s", dep)
			}
		}
	}
}

// realTUI runs the terminal UI headless: keys come from keys, the screen
// goes nowhere.
func realTUI(keys io.Reader) func(model.Model) (model.Model, error) {
	return func(m model.Model) (model.Model, error) {
		p := tea.NewProgram(m, tea.WithInput(keys), tea.WithOutput(io.Discard))
		final, err := p.Run()
		if fm, ok := final.(model.Model); ok {
			return fm, err
		}
		return m, err
	}
}

// TestQuitDuringStalledRequestExitsZero: q while the agent holds a request
// ends the program with status 0 within a second.
func TestQuitDuringStalledRequestExitsZero(t *testing.T) {
	cleanEnv(t)
	t.Setenv("AGENT_TOKEN", "synthetic-test-token")
	t.Setenv("REFRESH_INTERVAL", "10s")
	t.Setenv("REQUEST_TIMEOUT", "9s")
	stalled := make(chan struct{}, 8)
	release := make(chan struct{})
	defer close(release)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health/live", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"status":"ok"}`) })
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"status":"ok"}`) })
	mux.HandleFunc("/", func(_ http.ResponseWriter, r *http.Request) {
		stalled <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	agent := httptest.NewServer(mux)
	defer agent.Close()

	keys, typeKey := io.Pipe()
	defer func() { _ = typeKey.Close() }()
	done := make(chan int, 1)
	var stderr bytes.Buffer
	go func() { done <- run([]string{"-url", agent.URL}, io.Discard, &stderr, realTUI(keys)) }()

	select {
	case <-stalled:
	case <-time.After(5 * time.Second):
		t.Fatal("the first fetch never reached the agent")
	}
	start := time.Now()
	if _, err := io.WriteString(typeKey, "q"); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != exitOK {
			t.Errorf("exit %d, want 0; stderr %s", code, stderr.String())
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("exit took %s after q, want at most 1s", took)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the program did not end after q")
	}
}

// TestDemoAndFileModesNeverContactAgent: --demo and --file start the UI
// without a handshake or any other request to the agent.
func TestDemoAndFileModesNeverContactAgent(t *testing.T) {
	cleanEnv(t)
	logFile := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(logFile, []byte(`{"DownstreamStatus":200,"StartUTC":"2026-01-15T12:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-demo"}, {"-file", logFile}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			agent := newAgent(t, "1.0.0")
			var started bool
			if code := run(append([]string{"-url", agent.URL}, args...), io.Discard, io.Discard, startedTUI(&started)); code != exitOK || !started {
				t.Fatalf("exit %d, started %v", code, started)
			}
			if n := agent.requests.Load(); n != 0 {
				t.Errorf("%d agent requests, want none", n)
			}
		})
	}
}

// A failure of the UI, or a setting that only turns out wrong with the
// flags applied, ends with exit status 1 and says why.
func TestRunFailures(t *testing.T) {
	cleanEnv(t)
	var stderr bytes.Buffer
	broken := func(m model.Model) (model.Model, error) { return m, io.ErrClosedPipe }
	if code := run([]string{"--demo"}, io.Discard, &stderr, broken); code != 1 || !strings.Contains(stderr.String(), "Error running program") {
		t.Errorf("a UI that fails: exit %d, stderr %q", code, stderr.String())
	}
	stderr.Reset()
	t.Setenv("AGENT_TOKEN", "example-token")
	if code := run([]string{"--token-file", "/nonexistent"}, io.Discard, &stderr, noTUI(t)); code != 1 || !strings.Contains(stderr.String(), "not both") {
		t.Errorf("a token and a token file: exit %d, stderr %q", code, stderr.String())
	}
	if code := run([]string{"--help"}, io.Discard, io.Discard, noTUI(t)); code != 0 {
		t.Errorf("--help: exit %d", code)
	}
}

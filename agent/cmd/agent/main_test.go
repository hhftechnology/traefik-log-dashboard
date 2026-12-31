package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/middleware"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/routes"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

func TestRootEndpoint(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok","service":"traefik-log-dashboard-agent","version":"1.0.0"}`))
	})

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var response map[string]string
	if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if response["status"] != "ok" {
		t.Errorf("Expected status 'ok', got '%s'", response["status"])
	}

	if response["service"] != "traefik-log-dashboard-agent" {
		t.Errorf("Expected service 'traefik-log-dashboard-agent', got '%s'", response["service"])
	}
}

func TestStatusEndpoint(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		SystemMonitoring: true,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	req := httptest.NewRequest(http.MethodGet, "/api/logs/status", nil)
	w := httptest.NewRecorder()

	handler.HandleStatus(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var response map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	if response["status"] != "ok" {
		t.Errorf("Expected status 'ok', got '%v'", response["status"])
	}
}

func TestAuthenticationMiddleware(t *testing.T) {
	tests := []struct {
		name           string
		token          string
		authHeader     string
		expectedStatus int
	}{
		{
			name:           "Valid token",
			token:          "test-token",
			authHeader:     "Bearer test-token",
			expectedStatus: http.StatusOK,
		},
		{
			name:           "Invalid token",
			token:          "test-token",
			authHeader:     "Bearer wrong-token",
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:           "Missing auth header",
			token:          "test-token",
			authHeader:     "",
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:           "Invalid auth format",
			token:          "test-token",
			authHeader:     "Token test-token",
			expectedStatus: http.StatusUnauthorized,
		},
		{
			// v3 let everything through with no token; v4 refuses.
			name:           "No token configured",
			token:          "",
			authHeader:     "",
			expectedStatus: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authenticator := auth.NewAuthenticator(tt.token)

			handler := authenticator.Require(auth.ScopeRead, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("OK"))
			})

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			w := httptest.NewRecorder()

			handler.ServeHTTP(w, req)

			if w.Code != tt.expectedStatus {
				t.Errorf("Expected status %d, got %d", tt.expectedStatus, w.Code)
			}
		})
	}
}

// TestCORSHeaders: v3 sent Access-Control-Allow-Origin: * by default. v4
// sends no CORS header unless CORS_ALLOW_ORIGIN names origins.
func TestCORSHeaders(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		SystemMonitoring: true,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/logs/status", nil)
		req.Header.Set("Origin", "https://dashboard.example")
		w := httptest.NewRecorder()
		middleware.CORS(middleware.DefaultCORSConfig())(http.HandlerFunc(handler.HandleStatus)).ServeHTTP(w, req)
		return w
	}

	t.Setenv("CORS_ALLOW_ORIGIN", "")
	if got := call().Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("default: Access-Control-Allow-Origin %q, want none", got)
	}
	t.Setenv("CORS_ALLOW_ORIGIN", "https://dashboard.example")
	if got := call().Header().Get("Access-Control-Allow-Origin"); got != "https://dashboard.example" {
		t.Errorf("listed origin: Access-Control-Allow-Origin %q", got)
	}
}

func TestSystemResourcesEndpoint(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		SystemMonitoring: true,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	req := httptest.NewRequest(http.MethodGet, "/api/system/resources", nil)
	w := httptest.NewRecorder()

	handler.HandleSystemResources(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}

	var response map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	// Check if response contains expected fields
	if _, ok := response["cpu"]; !ok {
		t.Error("Expected 'cpu' field in response")
	}

	if _, ok := response["memory"]; !ok {
		t.Error("Expected 'memory' field in response")
	}

	if _, ok := response["disk"]; !ok {
		t.Error("Expected 'disk' field in response")
	}
}

func TestSystemResourcesDisabled(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		SystemMonitoring: false,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	req := httptest.NewRequest(http.MethodGet, "/api/system/resources", nil)
	w := httptest.NewRecorder()

	handler.HandleSystemResources(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", w.Code)
	}
}

// TestLegacyRouteAliases checks every guarded route is registered with its
// scope.
// v3 checked them with an OPTIONS request the default CORS wildcard
// answered; with no CORS by default, a read-only credential now shows each
// route exists (403, never 404) and is guarded by the stream or system
// scope.
func TestLegacyRouteAliases(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		SystemMonitoring: true,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	dir := t.TempDir()
	tokens := filepath.Join(dir, "tokens")
	if err := os.WriteFile(tokens, []byte("cli read "+auth.HashSecret("synthetic-read-secret")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	authenticator, err := auth.New(auth.Options{TokensFile: tokens})
	if err != nil {
		t.Fatal(err)
	}
	chain := middleware.Chain(
		middleware.Recovery(),
		middleware.SecurityHeaders(),
		middleware.RateLimit(cfg.RateLimitRPM),
		middleware.MaliciousPatternScanner(),
		middleware.Logger(),
		middleware.CORS(middleware.DefaultCORSConfig()),
	)

	mux := http.NewServeMux()
	registerRoutes(mux, chain, handler, authenticator)

	testCases := []struct {
		name string
		path string
	}{
		{name: "canonical stream path", path: "/api/logs/stream"},
		{name: "canonical resources path", path: "/api/system/resources"},
		{name: "v1 stream path", path: "/api/v1/logs/stream"},
		{name: "system logs path", path: "/api/system/logs"},
		{name: "v1 system", path: "/api/v1/system"},
		{name: "v1 log files", path: "/api/v1/log-files"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set(auth.TokenHeader, "synthetic-read-secret")
			w := httptest.NewRecorder()

			mux.ServeHTTP(w, req)

			if w.Code != http.StatusForbidden {
				t.Fatalf("Expected status 403 for %s with a read-only credential, got %d", tc.path, w.Code)
			}
		})
	}
}

// scopedMux is the agent's full route table behind a credential file with
// a read-only and a system credential.
func scopedMux(t *testing.T, cfg *config.Config) *http.ServeMux {
	t.Helper()
	tokens := filepath.Join(t.TempDir(), "tokens")
	file := "reader read " + auth.HashSecret("synthetic-read-secret") + "\n" +
		"ops read,stream,system " + auth.HashSecret("synthetic-system-secret") + "\n"
	if err := os.WriteFile(tokens, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	authenticator, err := auth.New(auth.Options{TokensFile: tokens})
	if err != nil {
		t.Fatal(err)
	}
	return buildMux(cfg, routes.NewHandler(cfg, state.NewStateManager(cfg)), authenticator)
}

func scopedGet(t *testing.T, mux http.Handler, path, secret string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if secret != "" {
		req.Header.Set(auth.TokenHeader, secret)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

// TestAgentNotifyRouteRemoved: the v3 notification relay, which sent to
// any URL a caller supplied, is gone (decision B3); even a credential with
// every scope gets 404 there, while the system routes it sat beside still
// answer.
func TestAgentNotifyRouteRemoved(t *testing.T) {
	cfg := &config.Config{AccessPath: t.TempDir(), ErrorPath: t.TempDir(), RateLimitRPM: 1000}
	mux := scopedMux(t, cfg)
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		body := strings.NewReader(`{"type":"discord","url":"https://hooks.invalid/x","message":"m","title":"t"}`)
		req := httptest.NewRequest(method, "/api/notify", body)
		req.Header.Set(auth.TokenHeader, "synthetic-system-secret")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s /api/notify = %d, want 404", method, w.Code)
		}
	}
	if w := scopedGet(t, mux, "/api/system/resources", "synthetic-system-secret"); w.Code != http.StatusOK {
		t.Errorf("/api/system/resources = %d", w.Code)
	}
}

// TestLegacyAliasesRetired: v3's /stream and /resources aliases had no
// caller and are gone (B3, provisional); even a credential with every
// scope gets 404 there, while the canonical routes still answer.
func TestLegacyAliasesRetired(t *testing.T) {
	cfg := &config.Config{AccessPath: t.TempDir(), ErrorPath: t.TempDir(), RateLimitRPM: 1000}
	mux := scopedMux(t, cfg)
	for _, path := range []string{"/stream", "/resources"} {
		if w := scopedGet(t, mux, path, "synthetic-system-secret"); w.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, w.Code)
		}
	}
	if w := scopedGet(t, mux, "/api/system/resources", "synthetic-system-secret"); w.Code != http.StatusOK {
		t.Errorf("/api/system/resources = %d", w.Code)
	}
}

// TestStatusDetailRequiresScope: callers without a credential get only
// health; the authenticated status needs a credential, and shows host
// paths and parser counters only to the system scope.
func TestStatusDetailRequiresScope(t *testing.T) {
	logDir := t.TempDir()
	cfg := &config.Config{AccessPath: logDir, ErrorPath: filepath.Join(logDir, "traefik.log"), RateLimitRPM: 1000, FollowMaxFiles: 32}
	mux := scopedMux(t, cfg)

	w := scopedGet(t, mux, "/api/logs/status", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("v3 status without a credential = %d %s", w.Code, w.Body)
	}
	if w := scopedGet(t, mux, "/api/logs/status", "synthetic-read-secret"); strings.Contains(w.Body.String(), logDir) {
		t.Fatalf("v3 status with read scope shows paths: %s", w.Body)
	}
	if w := scopedGet(t, mux, "/api/logs/status", "synthetic-system-secret"); !strings.Contains(w.Body.String(), logDir) {
		t.Fatalf("v3 status with system scope = %s", w.Body)
	}

	if w := scopedGet(t, mux, "/api/v1/status", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("v1 status without a credential = %d", w.Code)
	}
	if w := scopedGet(t, mux, "/api/v1/status", "wrong-secret"); w.Code != http.StatusUnauthorized {
		t.Fatalf("v1 status with a wrong credential = %d", w.Code)
	}
	w = scopedGet(t, mux, "/api/v1/status", "synthetic-read-secret")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), logDir) || strings.Contains(w.Body.String(), "parserMetrics") {
		t.Fatalf("v1 status with read scope = %d %s", w.Code, w.Body)
	}
	var st struct {
		Sources []struct {
			Kind, State string
			Paths       []string
		} `json:"sources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || len(st.Sources) != 2 || st.Sources[0].State != "waiting" {
		t.Fatalf("v1 status sources: %s", w.Body)
	}
	w = scopedGet(t, mux, "/api/v1/status", "synthetic-system-secret")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), logDir) || !strings.Contains(w.Body.String(), "parserMetrics") {
		t.Fatalf("v1 status with system scope = %d %s", w.Code, w.Body)
	}
}

// TestAgentRefusesToStartWithoutCredential: run stops at once with no
// credential, and starts with the explicit opt-out.
func TestAgentRefusesToStartWithoutCredential(t *testing.T) {
	cfg := shutdownConfig(t)
	cfg.AuthToken = ""
	if code := run(cfg, make(chan os.Signal), nil); code != 1 {
		t.Fatalf("run without a credential returned %d, want 1", code)
	}
	cfg.AuthDisabled = true
	quit := make(chan os.Signal, 2)
	code := make(chan int, 1)
	go func() {
		code <- run(cfg, quit, func(*state.StateManager, net.Addr) { quit <- syscall.SIGTERM })
	}()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("run with the opt-out returned %d, want 0", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run with the opt-out did not stop")
	}
}

// shutdownConfig is an agent config on a free port with its own state
// directory.
func shutdownConfig(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	stateDir := filepath.Join(root, "data", "v4", "agent")
	return &config.Config{
		ListenAddr:              ":0",
		AccessPath:              "/tmp/test-access.log",
		ErrorPath:               "/tmp/test-error.log",
		StateDir:                stateDir,
		CheckpointFile:          filepath.Join(stateDir, state.CheckpointFileName),
		LegacyPositionFile:      filepath.Join(root, "data", ".position"),
		CheckpointFlushInterval: time.Hour,
		ShutdownTimeout:         5 * time.Second,
		StreamBatchLines:        10,
		StreamFlushIntervalMS:   20,
		StreamMaxClients:        5,
		StreamMaxDurationSec:    300,
		StreamMaxBytesPerBatch:  64 * 1024,
		RateLimitRPM:            0,
		MonitorInterval:         2000,
		AuthToken:               shutdownToken,
	}
}

// shutdownToken is the synthetic credential of the shutdown tests' agent.
const shutdownToken = "synthetic-shutdown-token"

var testSource = state.Source{Path: "/tmp/test-access.log", Device: 1, Inode: 2, Generation: 1}

// TestFlushOnShutdown starts the agent with an open stream and a checkpoint
// that the hourly writer has not written, stops it with a signal and checks
// it returns 0 well inside the timeout with the checkpoint on disk.
func TestFlushOnShutdown(t *testing.T) {
	cfg := shutdownConfig(t)
	quit := make(chan os.Signal, 2)
	ready := make(chan net.Addr, 1)
	code := make(chan int, 1)
	go func() {
		code <- run(cfg, quit, func(sm *state.StateManager, addr net.Addr) {
			if err := sm.Checkpoints().Commit(state.ReaderDashboardIngest, testSource, 1234, 5); err != nil {
				t.Errorf("Commit: %v", err)
			}
			ready <- addr
		})
	}()
	addr := <-ready

	// An open stream must not hold the shutdown.
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/api/logs/stream", addr), nil) //nolint:noctx // ended by the shutdown
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(auth.TokenHeader, shutdownToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	if _, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
		t.Fatalf("stream did not start: %v", err)
	}

	start := time.Now()
	quit <- syscall.SIGTERM
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit code %d, want 0", c)
		}
	case <-time.After(cfg.ShutdownTimeout + time.Second):
		t.Fatal("the agent did not stop within the shutdown timeout")
	}
	t.Logf("stopped in %v with a stream open", time.Since(start))
	assertCheckpoint(t, cfg.CheckpointFile, 1234)
}

func assertCheckpoint(t *testing.T, path string, want int64) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test file
	if err != nil {
		t.Fatalf("checkpoint not flushed: %v", err)
	}
	var f struct {
		Version     int                `json:"version"`
		Checkpoints []state.Checkpoint `json:"checkpoints"`
	}
	if err := json.Unmarshal(data, &f); err != nil || f.Version != state.CheckpointFormatVersion || len(f.Checkpoints) != 1 || f.Checkpoints[0].Offset != want {
		t.Fatalf("checkpoint file %s (%v), want one checkpoint at %d", data, err, want)
	}
}

// TestSecondSignalForcesExit keeps the graceful stop waiting on a client
// that opened a connection and sent nothing, then checks a second signal
// ends the agent at once with a non-zero code.
func TestSecondSignalForcesExit(t *testing.T) {
	cfg := shutdownConfig(t)
	cfg.ShutdownTimeout = time.Minute
	quit := make(chan os.Signal, 2)
	ready := make(chan net.Addr, 1)
	code := make(chan int, 1)
	go func() {
		code <- run(cfg, quit, func(_ *state.StateManager, addr net.Addr) { ready <- addr })
	}()
	conn, err := net.Dial("tcp", (<-ready).String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // test
	quit <- syscall.SIGTERM
	select {
	case c := <-code:
		t.Fatalf("the agent stopped (%d) while a connection was still new", c)
	case <-time.After(300 * time.Millisecond):
	}
	start := time.Now()
	quit <- syscall.SIGINT
	select {
	case c := <-code:
		if c == 0 {
			t.Fatal("a forced exit must not report success")
		}
		t.Logf("forced exit %v after the second signal", time.Since(start))
	case <-time.After(2 * time.Second):
		t.Fatal("the second signal did not end the agent")
	}
}

// TestSIGTERMFlushesCheckpoint runs the agent as a real process, sends it
// SIGTERM and checks it exits 0 within the shutdown timeout with the
// checkpoint written.
func TestSIGTERMFlushesCheckpoint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs SIGTERM")
	}
	if os.Getenv(agentHelperEnv) != "" {
		t.Skip("helper")
	}
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentHelperProcess$", "-test.count=1") //nolint:gosec // the test binary itself
	cmd.Env = append(os.Environ(), agentHelperEnv+"="+root)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if sc.Text() == "ready" {
			break
		}
	}
	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for sc.Scan() {
		}
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("agent exited with %v", err)
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the agent did not exit within the shutdown timeout")
	}
	t.Logf("exited %v after SIGTERM", time.Since(start))
	assertCheckpoint(t, filepath.Join(root, "data", "v4", "agent", state.CheckpointFileName), 4321)
}

const agentHelperEnv = "TLD_AGENT_SIGTERM_ROOT"

// TestAgentHelperProcess is the agent process for TestSIGTERMFlushesCheckpoint.
func TestAgentHelperProcess(t *testing.T) {
	root := os.Getenv(agentHelperEnv)
	if root == "" {
		t.Skip("helper for TestSIGTERMFlushesCheckpoint")
	}
	cfg := shutdownConfig(t)
	cfg.StateDir = filepath.Join(root, "data", "v4", "agent")
	cfg.CheckpointFile = filepath.Join(cfg.StateDir, state.CheckpointFileName)
	cfg.LegacyPositionFile = filepath.Join(root, "data", ".position")
	cfg.ShutdownTimeout = 10 * time.Second
	quit := make(chan os.Signal, 2)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	code := run(cfg, quit, func(sm *state.StateManager, _ net.Addr) {
		_ = sm.Checkpoints().Commit(state.ReaderDashboardIngest, testSource, 4321, 1)
		fmt.Println("ready")
	})
	os.Exit(code)
}

func TestMain(m *testing.M) {
	// Setup: Create test log files
	os.WriteFile("/tmp/test-access.log", []byte("test log\n"), 0644)
	os.WriteFile("/tmp/test-error.log", []byte("test error\n"), 0644)

	// Run tests
	code := m.Run()

	// Cleanup: Remove test files
	os.Remove("/tmp/test-access.log")
	os.Remove("/tmp/test-error.log")

	os.Exit(code)
}

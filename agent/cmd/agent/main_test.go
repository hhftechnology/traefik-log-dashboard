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
		AuthToken:        "",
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
			name:           "No token configured",
			token:          "",
			authHeader:     "",
			expectedStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authenticator := auth.NewAuthenticator(tt.token)

			handler := authenticator.Middleware(func(w http.ResponseWriter, r *http.Request) {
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

func TestCORSHeaders(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		AuthToken:        "",
		SystemMonitoring: true,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	req := httptest.NewRequest(http.MethodOptions, "/api/logs/status", nil)
	w := httptest.NewRecorder()

	corsHandler := middleware.CORS(middleware.DefaultCORSConfig())(http.HandlerFunc(handler.HandleStatus))
	corsHandler.ServeHTTP(w, req)

	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("Expected CORS header not set")
	}
}

func TestSystemResourcesEndpoint(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		AuthToken:        "",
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
		AuthToken:        "",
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

func TestLegacyRouteAliases(t *testing.T) {
	cfg := &config.Config{
		AccessPath:       "/tmp/test-access.log",
		ErrorPath:        "/tmp/test-error.log",
		AuthToken:        "",
		SystemMonitoring: true,
		MonitorInterval:  2000,
		ListenAddr:       ":5000",
	}

	sm := state.NewStateManager(cfg)
	handler := routes.NewHandler(cfg, sm)
	authenticator := auth.NewAuthenticator(cfg.AuthToken)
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
		{name: "legacy stream path", path: "/stream"},
		{name: "legacy resources path", path: "/resources"},
		{name: "canonical stream path", path: "/api/logs/stream"},
		{name: "canonical resources path", path: "/api/system/resources"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, tc.path, nil)
			w := httptest.NewRecorder()

			mux.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("Expected status 200 for %s, got %d", tc.path, w.Code)
			}
		})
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
	}
}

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
	resp, err := http.Get(fmt.Sprintf("http://%s/api/logs/stream", addr)) //nolint:noctx // ended by the shutdown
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

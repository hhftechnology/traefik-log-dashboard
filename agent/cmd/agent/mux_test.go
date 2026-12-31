package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/routes"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

func testMux(t *testing.T) *http.ServeMux {
	t.Helper()
	cfg := &config.Config{AccessPath: filepath.Join(t.TempDir(), "access.log")}
	a, err := auth.New(auth.Options{Token: "synthetic-secret"})
	if err != nil {
		t.Fatal(err)
	}
	return buildMux(cfg, routes.NewHandler(cfg, state.NewStateManager(cfg)), a)
}

func getPath(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestRootWithoutDashboardBuild(t *testing.T) {
	t.Chdir(t.TempDir())
	mux := testMux(t)
	if w := getPath(mux, "/"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"service":"traefik-log-dashboard-agent"`) {
		t.Errorf("/: %d %s", w.Code, w.Body)
	}
	if w := getPath(mux, "/other"); w.Code != http.StatusNotFound {
		t.Errorf("/other: %d", w.Code)
	}
}

// With a dashboard build in web/dist the agent serves it, and any page
// address gets index.html.
func TestDashboardBuildIsServed(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for name, body := range map[string]string{"index.html": "<p>app</p>", "robots.txt": "none", "assets/app.js": "js"} {
		p := filepath.Join("web", "dist", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mux := testMux(t)
	for _, tc := range []struct {
		path, body, cache string
		status            int
	}{
		{"/", "<p>app</p>", "no-cache", 200},
		{"/agents/1", "<p>app</p>", "no-cache", 200},
		{"/robots.txt", "none", "", 200},
		{"/assets/app.js", "js", "immutable", 200},
		{"/api/none", "404", "", 404},
	} {
		w := getPath(mux, tc.path)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || !strings.Contains(w.Header().Get("Cache-Control"), tc.cache) {
			t.Errorf("%s: %d %q, Cache-Control %q", tc.path, w.Code, w.Body, w.Header().Get("Cache-Control"))
		}
	}
}

// A start that can't work ends with exit status 1.
func TestRunRefusesToStart(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	for name, set := range map[string]func(dir string, c *config.Config){
		"no credential":     func(_ string, c *config.Config) { c.AuthToken = "" },
		"no state":          func(_ string, c *config.Config) { c.StateDir = "" },
		"address taken":     func(_ string, c *config.Config) { c.ListenAddr = busy.Addr().String() },
		"broken cursor key": func(dir string, _ *config.Config) { writeState(t, dir, routes.CursorKeyFile, "short") },
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("POSITION_FILE", filepath.Join(base, ".position"))
			cfg := config.Load()
			cfg.AuthToken = "synthetic-secret"
			cfg.ListenAddr = "127.0.0.1:0"
			cfg.AccessPath, cfg.ErrorPath = filepath.Join(base, "logs", "a.log"), filepath.Join(base, "logs", "e.log")
			cfg.Warnings = []string{"a setting was renamed"}
			set(cfg.StateDir, cfg)
			quit := make(chan os.Signal, 1)
			quit <- os.Interrupt // a start that works by mistake stops again
			if code := run(cfg, quit, nil); code != 1 {
				t.Errorf("exit status %d, want 1", code)
			}
		})
	}
}

func writeState(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProbeURL(t *testing.T) {
	for addr, want := range map[string]string{
		":5000": "http://127.0.0.1:5000", "0.0.0.0:1": "http://127.0.0.1:1", "[::]:2": "http://[::1]:2", "agent.test:3": "http://agent.test:3",
	} {
		if got, err := probeURL(addr); err != nil || got != want+healthLivePath {
			t.Errorf("probeURL(%q) = %s, %v", addr, got, err)
		}
	}
	if _, err := probeURL("no port"); err == nil {
		t.Error("an address without a port gave no error")
	}
	if err := probe("http://bad host/"); err == nil {
		t.Error("a bad address gave no error")
	}
}

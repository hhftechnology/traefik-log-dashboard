package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/routes"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

func healthTestMux(t *testing.T, token string) *http.ServeMux {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		AccessPath:   dir + "/access.log",
		ErrorPath:    dir + "/error.log",
		AuthToken:    token,
		RateLimitRPM: 300,
		ListenAddr:   ":5000",
	}
	sm := state.NewStateManager(cfg)
	return buildMux(cfg, routes.NewHandler(cfg, sm), auth.NewAuthenticator(token))
}

// TestAgentHealthNotRateLimited: probes from one address are never refused
// by the rate limiter (#216, #165). v3 probed /api/logs/status, which sat
// behind the 300-per-minute limiter, so the 301st probe got 429.
func TestAgentHealthNotRateLimited(t *testing.T) {
	mux := healthTestMux(t, "")
	for i := range 1000 {
		req := httptest.NewRequest(http.MethodGet, healthLivePath, nil)
		req.RemoteAddr = "198.51.100.7:4000"
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("probe %d: status %d, want 200", i+1, w.Code)
		}
	}
	// The rest of the API keeps its limiter: the same address is refused
	// there once past the limit.
	limited := false
	for range 400 {
		req := httptest.NewRequest(http.MethodGet, "/api/logs/status", nil)
		req.RemoteAddr = "198.51.100.7:4000"
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("other routes lost their rate limiter")
	}
}

// TestAgentHealthBody: the unauthenticated body names no path, setting or
// version, needs no token even when the agent has one, and keeps the
// security headers.
func TestAgentHealthBody(t *testing.T) {
	mux := healthTestMux(t, "secret-token-value")
	req := httptest.NewRequest(http.MethodGet, healthLivePath, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || body["status"] != "ok" {
		t.Fatalf("body %s, want only status ok", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "/") {
		t.Fatalf("body holds a path: %s", w.Body.String())
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("security headers missing on the health route")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("health answer may be cached")
	}

	// HEAD answers too; other methods do not reach the health handler.
	req = httptest.NewRequest(http.MethodHead, healthLivePath, nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("HEAD: status %d, want 200", w.Code)
	}
	req = httptest.NewRequest(http.MethodPost, healthLivePath, nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatal("POST reached the health handler")
	}
}

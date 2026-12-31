package main

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/middleware"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/routes"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

// TestAgentTokenAltHeaderBehindBasicAuth puts a Basic Auth reverse proxy in
// front of the agent. The proxy owns Authorization; the agent credential
// travels in X-Agent-Token. The proxy's Basic credential is never taken as
// an agent credential. Synthetic credentials only.
func TestAgentTokenAltHeaderBehindBasicAuth(t *testing.T) {
	const agentSecret = "synthetic-agent-secret"
	cfg := &config.Config{AccessPath: "/tmp/test-access.log", ErrorPath: "/tmp/test-error.log", MonitorInterval: 2000}
	handler := routes.NewHandler(cfg, state.NewStateManager(cfg))
	mux := http.NewServeMux()
	registerRoutes(mux, middleware.Chain(middleware.Recovery(), middleware.Logger()), handler, auth.NewAuthenticator(agentSecret))
	agent := httptest.NewServer(mux)
	defer agent.Close()

	target, _ := url.Parse(agent.URL)
	rp := httputil.NewSingleHostReverseProxy(target)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "proxy-user" || pass != "proxy-pass" {
			w.Header().Set("WWW-Authenticate", `Basic realm="proxy"`)
			http.Error(w, "proxy: unauthorized", http.StatusUnauthorized)
			return
		}
		rp.ServeHTTP(w, r) // Authorization passes on, as Traefik's basicAuth does by default
	}))
	defer proxy.Close()

	call := func(basic bool, headers map[string]string) int {
		req, _ := http.NewRequest(http.MethodGet, proxy.URL+"/api/logs/access?lines=1", nil)
		if basic {
			req.SetBasicAuth("proxy-user", "proxy-pass")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if got := call(true, map[string]string{auth.TokenHeader: agentSecret}); got != http.StatusOK {
		t.Fatalf("Basic for the proxy + X-Agent-Token: %d, want 200", got)
	}
	if got := call(true, nil); got != http.StatusUnauthorized {
		t.Fatalf("Basic only: %d, want 401 from the agent", got)
	}
	if got := call(true, map[string]string{auth.TokenHeader: "wrong"}); got != http.StatusUnauthorized {
		t.Fatalf("wrong agent credential: %d, want 401", got)
	}
	if got := call(false, map[string]string{auth.TokenHeader: agentSecret}); got != http.StatusUnauthorized {
		t.Fatalf("no proxy credential: %d, want 401 from the proxy", got)
	}
}

package app

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
)

type acceptAll struct{}

func (acceptAll) Authenticate(*http.Request) (auth.Principal, error) {
	return auth.Principal{ID: "tester", Role: "admin"}, nil
}

// silentAgent answers the stream route and then sends only keep-alives.
func silentAgent(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": stream-start\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL
}

func agentConfig(t *testing.T, agentURL string) config.Config {
	t.Helper()
	c, err := config.Load(func(k string) (string, bool) {
		v, ok := map[string]string{
			"DASHBOARD_SHUTDOWN_TIMEOUT": "10s",
			"DASHBOARD_AGENT_URL":        agentURL,
			"DASHBOARD_AGENT_TOKEN":      "agent-secret",
			"DASHBOARD_UPDATE_CHECKS":    "off",
		}[k]
		return v, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newApp(t *testing.T, cfg config.Config, opts ...Option) *App {
	t.Helper()
	a, err := New(cfg, slog.New(slog.DiscardHandler), opts...)
	if err != nil {
		t.Fatal(err)
	}
	a.UseSetup(setupDone{})
	return a
}

func serve(t *testing.T, a *App) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- a.Serve(ctx, ln)
		close(finished)
	}()
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	return "http://" + ln.Addr().String(), cancel, done
}

// TestReleaseBuildRefusesStreams: without an authenticator the stream route
// answers 401, even with an agent configured.
func TestReleaseBuildRefusesStreams(t *testing.T) {
	a := newApp(t, agentConfig(t, silentAgent(t)))
	base, _, _ := serve(t, a)
	resp, err := http.Get(base + "/api/v1/agents/agent-1/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
}

// TestShutdownEndsOpenStreams: on shutdown an open stream gets end with
// reason server_shutdown and the process stops well inside the shutdown
// timeout instead of waiting for the stream.
func TestShutdownEndsOpenStreams(t *testing.T) {
	a := newApp(t, agentConfig(t, silentAgent(t)), WithAuthenticator(acceptAll{}))
	base, cancel, done := serve(t, a)
	resp, err := http.Get(base + "/api/v1/agents/agent-1/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	if l := <-lines; l != ": stream opened" {
		t.Fatalf("first line %q", l)
	}

	start := time.Now()
	cancel()
	var body strings.Builder
	for l := range lines {
		body.WriteString(l + "\n")
	}
	if !strings.Contains(body.String(), `"reason":"server_shutdown"`) {
		t.Errorf("stream ended without server_shutdown:\n%s", body.String())
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve waited for the stream")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("shutdown took %s", took)
	}
}

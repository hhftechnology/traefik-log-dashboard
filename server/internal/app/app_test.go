package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
)

func testConfig(t *testing.T, shutdown string) config.Config {
	t.Helper()
	c, err := config.Load(func(k string) (string, bool) {
		switch k {
		case "DASHBOARD_SHUTDOWN_TIMEOUT":
			return shutdown, true
		case "DASHBOARD_UPDATE_CHECKS":
			// No test reaches GitHub.
			return "off", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// slowApp serves /slow, which blocks until release is closed, on a local
// port, and returns the address and the channel Serve's result arrives on.
func slowApp(t *testing.T, a *App, started chan<- struct{}, release <-chan struct{}) (context.CancelFunc, string, <-chan error) {
	t.Helper()
	a.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/slow" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		close(started)
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
		_, _ = io.WriteString(w, "done")
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, ln) }()
	return cancel, ln.Addr().String(), done
}

func get(addr, path string) (string, error) {
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Get("http://" + addr + path)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func waitRefused(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = conn.Close()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("new connections were still accepted after shutdown began")
}

func TestShutdownDrainsInFlight(t *testing.T) {
	t.Run("in-flight request completes and new ones are refused", func(t *testing.T) {
		a := mustNew(t, testConfig(t, "5s"))
		workerDone := make(chan struct{})
		a.Go(func(ctx context.Context) {
			<-ctx.Done()
			close(workerDone)
		})
		started, release := make(chan struct{}), make(chan struct{})
		cancel, addr, done := slowApp(t, a, started, release)

		if _, err := get(addr, "/ping"); err != nil {
			t.Fatalf("server not serving: %v", err)
		}
		type result struct {
			body string
			err  error
		}
		inflight := make(chan result, 1)
		go func() {
			body, err := get(addr, "/slow")
			inflight <- result{body, err}
		}()
		<-started

		cancel() // what SIGTERM does through signal.NotifyContext
		waitRefused(t, addr)
		select {
		case <-workerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("background worker did not see the root context end")
		}
		select {
		case err := <-done:
			t.Fatalf("Serve returned %v before the in-flight request finished", err)
		default:
		}

		close(release)
		if r := <-inflight; r.err != nil || r.body != "done" {
			t.Fatalf("in-flight request: %q %v", r.body, r.err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Serve did not return after draining")
		}
	})

	t.Run("deadline honored", func(t *testing.T) {
		a := mustNew(t, testConfig(t, "100ms"))
		started, release := make(chan struct{}), make(chan struct{})
		defer close(release)
		cancel, addr, done := slowApp(t, a, started, release)
		inflight := make(chan error, 1)
		go func() {
			_, err := get(addr, "/slow")
			inflight <- err
		}()
		<-started

		begin := time.Now()
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Serve = %v, want a deadline error", err)
			}
			if took := time.Since(begin); took > 2*time.Second {
				t.Errorf("shutdown took %v with a 100ms deadline", took)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Serve ignored the shutdown deadline")
		}
		select {
		case err := <-inflight:
			if err == nil {
				t.Error("the stuck request finished normally; it should have been cut off")
			}
		case <-time.After(2 * time.Second):
			t.Error("the stuck connection was not closed after the deadline")
		}
	})

	t.Run("listen error is returned", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		c, err := config.Load(func(k string) (string, bool) {
			switch k {
			case "DASHBOARD_LISTEN_ADDR":
				return ln.Addr().String(), true
			case "DASHBOARD_UPDATE_CHECKS":
				return "off", true
			}
			return "", false
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mustNew(t, c).Run(context.Background()); err == nil {
			t.Fatal("Run on a taken port returned nil")
		}
	})
}

func TestReadinessRegistrationReachesHealthRoute(t *testing.T) {
	a := mustNew(t, testConfig(t, "1s"))
	a.RegisterReadiness("store", func(context.Context) error { return errors.New("down") })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, ln) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/api/v1/health/ready")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("ready = %d, want 503", resp.StatusCode)
	}
}

func mustNew(t *testing.T, c config.Config) *App {
	t.Helper()
	a, err := New(c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return a
}

func loadWith(t *testing.T, vars map[string]string) config.Config {
	t.Helper()
	c, err := config.Load(func(k string) (string, bool) {
		v, ok := vars[k]
		if !ok && k == "DASHBOARD_UPDATE_CHECKS" {
			return "off", true // no test reaches GitHub
		}
		return v, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWebAppWiring(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html><head></head><body>shell</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := mustNew(t, loadWith(t, map[string]string{
		"DASHBOARD_WEB_DIR": dir, "DASHBOARD_BASE_PATH": "/logs", "DASHBOARD_REFRESH_INTERVAL_MS": "7000",
	}))
	for path, want := range map[string]string{
		"/logs/settings":               `<base href="/logs/">`,
		"/logs/runtime-config.js":      `"refreshIntervalMs":7000`,
		"/logs/api/v1/settings/client": `"basePath":"/logs"`,
		"/api/v1/settings/client":      `"basePath":"/logs"`,
		"/logs/api/v1/nope":            `"error":"not_found"`,
	} {
		rec := httptest.NewRecorder()
		a.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: status %d body %q, want it to contain %s", path, rec.Code, rec.Body.String(), want)
		}
	}
}

func TestWebAppWithoutHeadFailsStart(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html><body></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(loadWith(t, map[string]string{"DASHBOARD_WEB_DIR": dir}), slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("New accepted an index.html with no <head>")
	}
}

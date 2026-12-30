package routes

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

func TestV1ErrorLogsPagingAndLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traefik.log")
	now := time.Now().UTC()
	line := func(age time.Duration, level, msg string) string {
		return `{"level":"` + level + `","time":"` + now.Add(-age).Format(time.RFC3339) + `","message":"` + msg + `"}`
	}
	writeLines(t, path, []string{
		line(90*24*time.Hour, "error", "very old"), line(4*time.Minute, "error", "one"), line(3*time.Minute, "info", "two"),
		v1AccessLine(now, "GET", "/", 200), line(2*time.Minute, "warn", "three"), line(time.Minute, "error", "four"),
	})
	h := NewHandler(&config.Config{AccessPath: path + ".none", ErrorPath: path, FollowMaxFiles: 32}, nil)

	w, p := getV1(t, h.HandleV1ErrorLogs, "/?limit=2", nil)
	if w.Code != http.StatusOK || len(p.Items) != 2 || p.NextCursor == nil {
		t.Fatalf("first page: %d %s", w.Code, w.Body)
	}
	w, p = getV1(t, h.HandleV1ErrorLogs, "/?limit=2&cursor="+url.QueryEscape(*p.NextCursor), nil)
	if w.Code != http.StatusOK || len(p.Items) != 2 || p.Items[0].Level != "info" || p.NextCursor == nil {
		t.Fatalf("second page: %d %s, want the info and first error records", w.Code, w.Body)
	}
	// Only the record from before the default interval is left.
	if w, p = getV1(t, h.HandleV1ErrorLogs, "/?limit=2&cursor="+url.QueryEscape(*p.NextCursor), nil); len(p.Items) != 0 || p.NextCursor != nil {
		t.Errorf("last page: %d %s, want it empty", w.Code, w.Body)
	}
	if w, p = getV1(t, h.HandleV1ErrorLogs, "/?level=error", nil); len(p.Items) != 2 {
		t.Errorf("level=error: %d %s", w.Code, w.Body)
	}
	to := url.QueryEscape(now.Add(-150 * time.Second).Format(time.RFC3339))
	if w, p = getV1(t, h.HandleV1ErrorLogs, "/?to="+to, nil); len(p.Items) != 2 {
		t.Errorf("to: %d %s", w.Code, w.Body)
	}
	for query, code := range map[string]string{"level=loud": "validation_failed", "cursor=abc": "cursor_invalid"} {
		if w, _ := getV1(t, h.HandleV1ErrorLogs, "/?"+query, nil); w.Code != http.StatusBadRequest || errorCode(t, w) != code {
			t.Errorf("%s: %d %s", query, w.Code, w.Body)
		}
	}
}

func TestV1AccessLogFilters(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	writeLines(t, filepath.Join(dir, "access.log"), []string{
		v1AccessLine(now.Add(-3*time.Minute), "POST", "/a", 404),
		v1AccessLine(now.Add(-2*time.Minute), "GET", "/b", 200),
		v1AccessLine(now.Add(-time.Minute), "GET", "/c", 0),
	})
	h := NewHandler(&config.Config{AccessPath: dir, FollowMaxFiles: 32}, nil)
	for query, want := range map[string]int{
		"method=POST": 1, "status=404": 1, "status=2xx": 1, "service=app@docker": 3, "service=other": 0, "host=app.example.test&method=GET": 2, "router=none": 0,
	} {
		if w, p := getV1(t, h.HandleV1AccessLogs, "/?"+query, nil); w.Code != http.StatusOK || len(p.Items) != want {
			t.Errorf("%s: %d records (%d), want %d", query, len(p.Items), w.Code, want)
		}
	}
}

func TestStreamRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	appendLines(t, path, 1, 3, 200)
	h := NewHandler(streamConfig(path), nil)
	for _, tc := range []struct {
		name, method, query string
		status              int
		code                string
	}{
		{"method", http.MethodPost, "", 405, "method_not_allowed"},
		{"reader name", http.MethodGet, "?reader=Not_Valid", 400, "bad_request"},
		{"cursor", http.MethodGet, "?cursor=abc", 400, "cursor_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.HandleStreamLogs(w, httptest.NewRequest(tc.method, "/"+tc.query, nil))
			if w.Code != tc.status || errorCode(t, w) != tc.code {
				t.Errorf("%d %s, want %d %s", w.Code, w.Body, tc.status, tc.code)
			}
		})
	}
	w := httptest.NewRecorder()
	h.HandleStreamLogs(noFlush{w}, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("a writer that can't stream: %d", w.Code)
	}
	if n := h.streamClients.Load(); n != 0 {
		t.Errorf("%d streams still counted", n)
	}
}

// A reader's stream is refused, not started from the wrong place, when its
// checkpoints can't be read.
func TestStreamCorruptCheckpoints(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "access.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	appendLines(t, path, 1, 3, 200)
	cfg := streamConfig(path)
	cfg.StateDir = filepath.Join(dir, "state")
	sm, err := state.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	file := sm.Checkpoints().Path()
	if err := sm.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if sm, err = state.Open(cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sm.Close(t.Context()) }()
	w := httptest.NewRecorder()
	NewHandler(cfg, sm).HandleStreamLogs(w, httptest.NewRequest(http.MethodGet, "/?reader=dashboard", nil))
	if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "checkpoint_corrupt" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestCursorKeyUnusable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, CursorKeyFile), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCursorKey(dir); err == nil || !strings.Contains(err.Error(), "5 bytes") {
		t.Errorf("a short key: %v", err)
	}
	if _, err := LoadCursorKey(filepath.Join(dir, CursorKeyFile)); err == nil {
		t.Error("a file as the directory gave no error")
	}
}

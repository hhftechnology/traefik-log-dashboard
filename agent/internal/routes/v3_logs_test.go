package routes

import (
	"compress/gzip"
	"encoding/json"
	"io"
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

func call(h http.HandlerFunc, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

// v3Answer is the v3 log answer: records and where the next read starts.
type v3Answer struct {
	Logs []struct {
		RequestPath string `json:"RequestPath"`
	} `json:"logs"`
	Positions []struct {
		Position int64 `json:"position"`
	} `json:"positions"`
}

func readV3(t *testing.T, h http.HandlerFunc, target string) v3Answer {
	t.Helper()
	w := call(h, target)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", target, w.Code, w.Body)
	}
	var a v3Answer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("%s: %v", target, err)
	}
	return a
}

func lastPath(a v3Answer) string {
	if len(a.Logs) == 0 {
		return ""
	}
	return a.Logs[len(a.Logs)-1].RequestPath
}

// logsHandler returns a handler over a directory with access.log (n lines),
// error.log and access.log.1.gz (3 lines).
func logsHandler(t *testing.T, n int) (*Handler, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	lines := make([]string, n)
	for i := range lines {
		lines[i] = v1AccessLine(at.Add(time.Duration(i)*time.Second), "GET", reqPath(i), 200)
	}
	writeLines(t, filepath.Join(dir, "access.log"), lines)
	writeLines(t, filepath.Join(dir, "error.log"), []string{`{"level":"error","time":"2026-01-02T03:04:05Z","message":"boom"}`})
	f, err := os.Create(filepath.Join(dir, "access.log.1.gz")) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := io.WriteString(gz, strings.Join(lines[:3], "\n")+"\nnot a record\n"); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AccessPath: filepath.Join(dir, "access.log"), ErrorPath: filepath.Join(dir, "error.log"), SystemMonitoring: true,
		StreamBatchLines: 10, StreamFlushIntervalMS: 5, StreamMaxClients: 1, StreamMaxDurationSec: 1, StreamMaxBytesPerBatch: 4096,
	}
	return NewHandler(cfg, state.NewStateManager(cfg)), cfg
}

func TestV3LogPositions(t *testing.T) {
	h, _ := logsHandler(t, 6)
	all := readV3(t, h.HandleAccessLogs, "/api/logs/access?position=0")
	if len(all.Logs) != 6 || lastPath(all) != reqPath(5) || len(all.Positions) != 1 {
		t.Fatalf("from the start: %+v", all)
	}
	for _, target := range []string{"?lines=2", "?tail=true&lines=2", "?position=-1&lines=2", "?position=0&lines=2"} {
		if a := readV3(t, h.HandleAccessLogs, "/api/logs/access"+target); len(a.Logs) != 2 || lastPath(a) != reqPath(5) {
			t.Errorf("%s gave %+v, want the last 2 records", target, a.Logs)
		}
	}
	if a := readV3(t, h.HandleErrorLogs, "/api/logs/error"); len(a.Logs) > 1 {
		t.Errorf("error log gave %d records", len(a.Logs))
	}
}

func TestV3LogDirectory(t *testing.T) {
	h, cfg := logsHandler(t, 6)
	file := cfg.AccessPath
	cfg.AccessPath = filepath.Dir(file)
	for _, target := range []string{"?lines=2", "?position=0&lines=2"} {
		if a := readV3(t, h.HandleAccessLogs, "/api/logs/access"+target); len(a.Logs) != 2 || lastPath(a) != reqPath(5) {
			t.Errorf("%s gave %+v, want the last 2 records", target, a.Logs)
		}
	}
	var sizes struct {
		Summary struct {
			TotalFiles int `json:"total_files"`
		} `json:"summary"`
	}
	if w := call(h.HandleSystemLogs, "/api/system/logs"); json.Unmarshal(w.Body.Bytes(), &sizes) != nil || sizes.Summary.TotalFiles != 3 {
		t.Errorf("log sizes: %d %s", w.Code, w.Body)
	}
	cfg.AccessPath = filepath.Join(cfg.AccessPath, "none")
	for _, fn := range []http.HandlerFunc{h.HandleAccessLogs, h.HandleSystemLogs} {
		if w := call(fn, "/"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), filepath.Dir(file)) {
			t.Errorf("a missing path: %d %s, want 500 without the directory", w.Code, w.Body)
		}
	}
}

func TestV3GetLog(t *testing.T) {
	h, _ := logsHandler(t, 6)
	if a := readV3(t, h.HandleGetLog, "/api/logs/get?filename=access.log&lines=2"); len(a.Logs) != 2 || a.Logs[0].RequestPath != reqPath(0) {
		t.Errorf("the first 2 records: %+v", a.Logs)
	}
	if w := call(h.HandleGetLog, "/api/logs/get"); w.Code != http.StatusBadRequest {
		t.Errorf("no file name: %d", w.Code)
	}
}

func TestV3SystemResources(t *testing.T) {
	h, cfg := logsHandler(t, 3)
	cfg.DiskPaths = []string{filepath.Join(t.TempDir(), "none")}
	if w := call(h.HandleSystemResources, "/"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), cfg.DiskPaths[0]) {
		t.Errorf("a missing disk path: %d %s", w.Code, w.Body)
	}
}

// noFlush hides the recorder's Flush.
type noFlush struct{ http.ResponseWriter }

func TestV3StreamEnds(t *testing.T) {
	h, cfg := logsHandler(t, 3)
	stream := func(target string) string { return call(h.HandleStreamAccessLogs, target).Body.String() }

	if got := stream("/?position=-1"); strings.Contains(got, "event: log") || !strings.Contains(got, ": keep-alive") || !strings.HasSuffix(got, "event: end\ndata: stream timeout\n\n") {
		t.Errorf("from the end: %q", got)
	}
	if err := os.Remove(cfg.AccessPath); err != nil {
		t.Fatal(err)
	}
	if got := stream("/?position=-1"); !strings.HasSuffix(got, "event: end\ndata: stream error\n\n") {
		t.Errorf("a file that is gone: %q", got)
	}

	w := httptest.NewRecorder()
	h.HandleStreamAccessLogs(noFlush{w}, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("a writer that can't stream: %d", w.Code)
	}
	h.streamClients.Store(1)
	if w := call(h.HandleStreamAccessLogs, "/"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("one client too many: %d", w.Code)
	}
}

// Both kinds of file are paged to the end without losing or repeating a
// record: a plain file newest first, an archive oldest first.
func TestV1LogFilePaging(t *testing.T) {
	h, cfg := logsHandler(t, 5)
	cfg.AccessPath = filepath.Dir(cfg.AccessPath)
	for name, want := range map[string][]string{
		"access.log":      {reqPath(4), reqPath(3), reqPath(2), reqPath(1), reqPath(0)},
		"access.log.1.gz": {reqPath(0), reqPath(1), reqPath(2)},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			target := "/?limit=2"
			for range 5 {
				w, page := getV1(t, h.HandleV1LogFile, target, map[string]string{"fileName": name})
				if w.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", target, w.Code, w.Body)
				}
				for _, it := range page.Items {
					got = append(got, *it.Path)
				}
				if page.NextCursor == nil {
					break
				}
				target = "/?limit=2&cursor=" + url.QueryEscape(*page.NextCursor)
			}
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("read %v, want %v", got, want)
			}
		})
	}
}

func TestV1LogFileRefusals(t *testing.T) {
	h, cfg := logsHandler(t, 5)
	path := cfg.AccessPath
	_, page := getV1(t, h.HandleV1LogFile, "/?limit=2", map[string]string{"fileName": "access.log"})
	if page.NextCursor == nil {
		t.Fatal("no cursor to test with")
	}
	broken := filepath.Join(filepath.Dir(path), "access.log.2.gz")
	if err := os.WriteFile(broken, []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.AccessPath = path + "," + broken
	for _, tc := range []struct {
		name, file, query string
		status            int
		code              string
	}{
		{"unknown parameter", "access.log", "?status=200", 400, "validation_failed"},
		{"bad limit", "access.log", "?limit=x", 400, "validation_failed"},
		{"unlisted file", "other.log", "", 404, "not_found"},
		{"bad cursor", "access.log", "?cursor=abc", 400, "cursor_invalid"},
		{"not gzip", "access.log.2.gz", "", 500, "internal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := getV1(t, h.HandleV1LogFile, "/"+tc.query, map[string]string{"fileName": tc.file})
			if w.Code != tc.status || errorCode(t, w) != tc.code {
				t.Errorf("%d %s, want %d %s", w.Code, w.Body, tc.status, tc.code)
			}
		})
	}
	// Another file under the same name: the old cursor no longer fits.
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path, []string{v1AccessLine(time.Now(), "GET", "/new", 200)})
	w, _ := getV1(t, h.HandleV1LogFile, "/?cursor="+url.QueryEscape(*page.NextCursor), map[string]string{"fileName": "access.log"})
	if w.Code != http.StatusConflict || errorCode(t, w) != "cursor_expired" {
		t.Errorf("a replaced file: %d %s", w.Code, w.Body)
	}
}

// Operations without parameters refuse any.
func TestV1RefusesUnknownParameters(t *testing.T) {
	h, _ := logsHandler(t, 3)
	for name, fn := range map[string]http.HandlerFunc{"status": h.HandleV1Status, "system": h.HandleV1System, "log files": h.HandleV1LogFiles} {
		if w := call(fn, "/?x=1"); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation_failed" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	for _, query := range []string{
		"to=later", "from=soon", "from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z", "pathPrefix=x",
		"method=" + strings.Repeat("x", 2000), "service=" + strings.Repeat("x", 2000), "host=" + strings.Repeat("x", 5000),
	} {
		if w := call(h.HandleV1AccessLogs, "/?"+query); w.Code != http.StatusBadRequest {
			t.Errorf("%.40s: %d %s", query, w.Code, w.Body)
		}
	}
}

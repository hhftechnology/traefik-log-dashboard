package routes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

// v1AccessLine is a Traefik JSON access line at t.
func v1AccessLine(t time.Time, method, path string, status int) string {
	return fmt.Sprintf(`{"StartUTC":%q,"ClientHost":"203.0.113.7","RequestMethod":%q,"RequestHost":"app.example.test","RequestPath":%q,"DownstreamStatus":%d,"Duration":12000000,"DownstreamContentSize":512,"ServiceName":"app@docker","RouterName":"app-router@docker","entryPointName":"websecure"}`,
		t.UTC().Format(time.RFC3339Nano), method, path, status)
}

func writeLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type v1Page struct {
	Items []struct {
		ID     string  `json:"id"`
		Time   string  `json:"time"`
		Path   *string `json:"path"`
		Status *int    `json:"status"`
		Method *string `json:"method"`
		Level  string  `json:"level"`
		Source *string `json:"source"`
	} `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

func getV1(t *testing.T, h http.HandlerFunc, target string, pathValues map[string]string) (*httptest.ResponseRecorder, v1Page) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range pathValues {
		r.SetPathValue(k, v)
	}
	w := httptest.NewRecorder()
	h(w, r)
	var p v1Page
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatalf("%s: %v: %s", target, err, w.Body)
		}
	}
	return w, p
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return e.Error
}

func TestV1AccessLogsNewestFirstPaging(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	var lines []string
	for i := range 7 {
		status := 200
		if i%2 == 1 {
			status = 502
		}
		lines = append(lines, v1AccessLine(now.Add(time.Duration(i-10)*time.Minute), "GET", fmt.Sprintf("/p/%d?secret=1", i), status))
	}
	lines = append(lines, "not a log line", `{"level":"error","message":"own log","time":"`+now.Format(time.RFC3339)+`"}`)
	writeLines(t, filepath.Join(dir, "access.log"), lines)
	h := NewHandler(&config.Config{AccessPath: dir, ErrorPath: filepath.Join(dir, "none.log"), FollowMaxFiles: 32}, nil)

	w, p := getV1(t, h.HandleV1AccessLogs, "/api/v1/logs/access?limit=3", nil)
	if w.Code != http.StatusOK || len(p.Items) != 3 || p.NextCursor == nil {
		t.Fatalf("first page = %d %s", w.Code, w.Body)
	}
	if *p.Items[0].Path != "/p/6" || *p.Items[2].Path != "/p/4" {
		t.Fatalf("not newest first, or query string kept: %s", w.Body)
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("the query string reached the page")
	}
	seen := map[string]bool{}
	got := 0
	cursor := ""
	for page := 0; page < 5; page++ {
		target := "/api/v1/logs/access?limit=3"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		w, p = getV1(t, h.HandleV1AccessLogs, target, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("page %d = %d %s", page, w.Code, w.Body)
		}
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Fatalf("record %s on two pages", it.ID)
			}
			seen[it.ID] = true
			got++
		}
		if p.NextCursor == nil {
			break
		}
		cursor = *p.NextCursor
	}
	if got != 7 {
		t.Fatalf("paged %d records, want 7", got)
	}

	w, p = getV1(t, h.HandleV1AccessLogs, "/api/v1/logs/access?status=5xx", nil)
	if w.Code != http.StatusOK || len(p.Items) != 3 {
		t.Fatalf("status=5xx = %d %s", w.Code, w.Body)
	}
	w, p = getV1(t, h.HandleV1AccessLogs, "/api/v1/logs/access?pathPrefix=/p/3", nil)
	if w.Code != http.StatusOK || len(p.Items) != 1 {
		t.Fatalf("pathPrefix = %d %s", w.Code, w.Body)
	}
	// An interval that ends before the records holds none.
	w, p = getV1(t, h.HandleV1AccessLogs, "/api/v1/logs/access?to="+url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339)), nil)
	if w.Code != http.StatusOK || len(p.Items) != 0 || p.NextCursor != nil {
		t.Fatalf("old interval = %d %s", w.Code, w.Body)
	}

	for target, code := range map[string]string{
		"/api/v1/logs/access?limit=0":         "validation_failed",
		"/api/v1/logs/access?limit=1001":      "validation_failed",
		"/api/v1/logs/access?path=/etc":       "validation_failed",
		"/api/v1/logs/access?status=600":      "validation_failed",
		"/api/v1/logs/access?method=get":      "validation_failed",
		"/api/v1/logs/access?cursor=abc":      "cursor_invalid",
		"/api/v1/logs/access?limit=1&limit=2": "validation_failed",
	} {
		if w, _ := getV1(t, h.HandleV1AccessLogs, target, nil); w.Code != http.StatusBadRequest || errorCode(t, w) != code {
			t.Errorf("%s = %d %s, want 400 %s", target, w.Code, w.Body, code)
		}
	}
}

func TestV1AccessCursorBoundToRoute(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	writeLines(t, filepath.Join(dir, "access.log"), []string{
		v1AccessLine(now.Add(-2*time.Minute), "GET", "/a", 200),
		v1AccessLine(now.Add(-time.Minute), "GET", "/b", 200),
	})
	h := NewHandler(&config.Config{AccessPath: dir, ErrorPath: filepath.Join(dir, "access.log"), FollowMaxFiles: 32}, nil)
	_, p := getV1(t, h.HandleV1AccessLogs, "/api/v1/logs/access?limit=1", nil)
	if p.NextCursor == nil {
		t.Fatal("no cursor")
	}
	// The access cursor is no error cursor.
	if w, _ := getV1(t, h.HandleV1ErrorLogs, "/api/v1/logs/error?cursor="+*p.NextCursor, nil); w.Code != http.StatusBadRequest || errorCode(t, w) != "cursor_invalid" {
		t.Fatalf("error route with access cursor = %d %s", w.Code, w.Body)
	}
	// Another agent's key refuses it.
	other := NewHandler(&config.Config{AccessPath: dir, FollowMaxFiles: 32}, nil)
	other.SetStreamIdentity("other", []byte("0123456789abcdef0123456789abcdef"))
	if w, _ := getV1(t, other.HandleV1AccessLogs, "/api/v1/logs/access?cursor="+*p.NextCursor, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("other agent = %d", w.Code)
	}
	// A replaced file makes the cursor expire.
	path := filepath.Join(dir, "access.log")
	_ = os.Remove(path)
	writeLines(t, path, []string{v1AccessLine(now, "GET", "/c", 200)})
	if w, _ := getV1(t, h.HandleV1AccessLogs, "/api/v1/logs/access?cursor="+*p.NextCursor, nil); w.Code != http.StatusConflict || errorCode(t, w) != "cursor_expired" {
		t.Fatalf("replaced file = %d %s", w.Code, w.Body)
	}
}

// TestErrorLogsForwarded is the agent half: Traefik's own log is read
// newest first, its levels mapped to the contract's, from the lowest level
// asked for.
func TestErrorLogsForwarded(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	errLine := func(at time.Time, level, msg string) string {
		return fmt.Sprintf(`{"level":%q,"message":%q,"time":%q,"providerName":"docker"}`, level, msg, at.Format(time.RFC3339))
	}
	path := filepath.Join(dir, "traefik.log")
	writeLines(t, path, []string{
		errLine(now.Add(-3*time.Minute), "info", "started"),
		errLine(now.Add(-2*time.Minute), "warning", "slow"),
		errLine(now.Add(-time.Minute), "error", "boom"),
	})
	h := NewHandler(&config.Config{AccessPath: filepath.Join(dir, "access.log"), ErrorPath: path, FollowMaxFiles: 32}, nil)
	w, p := getV1(t, h.HandleV1ErrorLogs, "/api/v1/logs/error", nil)
	if w.Code != http.StatusOK || len(p.Items) != 3 || p.Items[0].Level != "error" || p.Items[1].Level != "warn" {
		t.Fatalf("error page = %d %s", w.Code, w.Body)
	}
	if p.Items[0].Source == nil || *p.Items[0].Source != "docker" {
		t.Fatalf("source: %s", w.Body)
	}
	w, p = getV1(t, h.HandleV1ErrorLogs, "/api/v1/logs/error?level=warn", nil)
	if w.Code != http.StatusOK || len(p.Items) != 2 {
		t.Fatalf("level=warn = %d %s", w.Code, w.Body)
	}
	if w, _ := getV1(t, h.HandleV1ErrorLogs, "/api/v1/logs/error?level=verbose", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("bad level = %d", w.Code)
	}
}

// TestGetLogFilenameTraversalRejected: a file name must be one the listing
// returns; separators and dot segments are refused with 400 on both the v3
// and the v1 route, and never reach the file system.
func TestGetLogFilenameTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")
	if err := os.Mkdir(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(dir, "secret.log"), []string{v1AccessLine(time.Now(), "GET", "/secret", 200)})
	writeLines(t, filepath.Join(logDir, "access.log"), []string{v1AccessLine(time.Now(), "GET", "/ok", 200)})
	h := NewHandler(&config.Config{AccessPath: logDir, ErrorPath: filepath.Join(dir, "none.log"), FollowMaxFiles: 32}, nil)

	for _, name := range []string{"../secret.log", "..", "a/b.log", `a\b.log`, "/etc/passwd", ".hidden", "..%2fsecret.log"} {
		w, _ := getV1(t, h.HandleGetLog, "/api/logs/get?filename="+url.QueryEscape(name), nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("v3 %q = %d %s, want 400", name, w.Code, w.Body)
		}
		w, _ = getV1(t, h.HandleV1LogFile, "/api/v1/log-files/x", map[string]string{"fileName": name})
		if w.Code != http.StatusBadRequest {
			t.Errorf("v1 %q = %d %s, want 400", name, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "/secret") {
			t.Fatalf("%q read the file outside the log directory", name)
		}
	}
	if w, _ := getV1(t, h.HandleGetLog, "/api/logs/get?filename=other.log", nil); w.Code != http.StatusNotFound {
		t.Errorf("unlisted name = %d", w.Code)
	}
	if w, _ := getV1(t, h.HandleGetLog, "/api/logs/get?filename=access.log", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/ok") {
		t.Errorf("listed name = %d %s", w.Code, w.Body)
	}
	w, p := getV1(t, h.HandleV1LogFile, "/api/v1/log-files/access.log", map[string]string{"fileName": "access.log"})
	if w.Code != http.StatusOK || len(p.Items) != 1 || *p.Items[0].Path != "/ok" {
		t.Errorf("v1 listed name = %d %s", w.Code, w.Body)
	}
}

func TestV1LogFilesListing(t *testing.T) {
	dir := t.TempDir()
	writeLines(t, filepath.Join(dir, "access.log"), []string{"x"})
	writeLines(t, filepath.Join(dir, "access.log.1.gz"), []string{"x"})
	writeLines(t, filepath.Join(dir, "traefik.log"), []string{"y"})
	writeLines(t, filepath.Join(dir, "bad name.log"), []string{"z"})
	h := NewHandler(&config.Config{AccessPath: dir, ErrorPath: filepath.Join(dir, "traefik.log"), FollowMaxFiles: 32}, nil)
	w := httptest.NewRecorder()
	h.HandleV1LogFiles(w, httptest.NewRequest(http.MethodGet, "/api/v1/log-files", nil))
	var list logFileListV1
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if list.FileCount != 3 || list.TotalSizeBytes != 6 {
		t.Fatalf("list = %+v", list)
	}
	kinds := map[string]string{}
	for _, it := range list.Items {
		kinds[it.Name] = it.Kind
		if it.Compressed != strings.HasSuffix(it.Name, ".gz") {
			t.Errorf("%s compressed = %v", it.Name, it.Compressed)
		}
	}
	if kinds["traefik.log"] != "error" || kinds["access.log"] != "access" {
		t.Fatalf("kinds %v", kinds)
	}
	if strings.Contains(w.Body.String(), dir) {
		t.Fatalf("the listing shows host paths: %s", w.Body)
	}
	// An error file is not read as access records.
	if w, _ := getV1(t, h.HandleV1LogFile, "/api/v1/log-files/traefik.log", map[string]string{"fileName": "traefik.log"}); w.Code != http.StatusBadRequest {
		t.Fatalf("error file = %d", w.Code)
	}
}

// TestSystemMonitoringDisabledNot403 (#183): with monitoring off both the v1
// and the v3 route answer 200, never 403; the v1 body says disabled, with
// null values and no disks. v3 agents before 2026-02-06 (8835fcd) answered
// 403, and the v3 dashboards passed that status on.
func TestSystemMonitoringDisabledNot403(t *testing.T) {
	h := NewHandler(&config.Config{SystemMonitoring: false}, nil)
	w := httptest.NewRecorder()
	h.HandleV1System(w, httptest.NewRequest(http.MethodGet, "/api/v1/system", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("v1 = %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["monitoring"] != "disabled" || body["collectedAt"] != nil || fmt.Sprint(body["disks"]) != "[]" {
		t.Fatalf("v1 body %s", w.Body)
	}
	cpu := body["cpu"].(map[string]any)
	if cpu["usagePercent"] != nil || cpu["cores"] != nil {
		t.Fatalf("v1 cpu %v", cpu)
	}
	w = httptest.NewRecorder()
	h.HandleSystemResources(w, httptest.NewRequest(http.MethodGet, "/api/system/resources", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("v3 = %d", w.Code)
	}
}

func TestV1SystemReportsConfiguredDisks(t *testing.T) {
	dir := t.TempDir()
	h := NewHandler(&config.Config{SystemMonitoring: true, DiskPaths: []string{dir}}, nil)
	w := httptest.NewRecorder()
	h.HandleV1System(w, httptest.NewRequest(http.MethodGet, "/api/v1/system", nil))
	var body systemV1
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if body.Monitoring != "enabled" || body.CollectedAt == nil || len(body.Disks) != 1 || body.Disks[0].Path != dir || body.Disks[0].TotalBytes == nil {
		t.Fatalf("body %s", w.Body)
	}
}

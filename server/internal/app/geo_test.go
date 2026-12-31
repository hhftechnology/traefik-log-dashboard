package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestMissingGeoIPFileDoesNotStopStart: a GEOIP_LOCAL_DB_PATH that names
// no file starts the server, and readiness reports an optional geoip check
// that names neither the file nor its folder (#151, #134, #93).
func TestMissingGeoIPFileDoesNotStopStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GeoLite2-City.mmdb")
	a := mustNew(t, loadWith(t, map[string]string{"GEOIP_LOCAL_DB_PATH": path}))
	t.Cleanup(a.stopWork)
	if st := a.geo.Status(); !st.Configured || st.Loaded || st.Error == "" {
		t.Fatalf("geo status = %+v", st)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health/ready", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"name":"geoip"`) || !strings.Contains(body, "does not exist") {
		t.Fatalf("ready = %d %s, want 200 with a failing optional geoip check", rec.Code, body)
	}
	if strings.Contains(body, dir) || strings.Contains(body, "GeoLite2-City.mmdb") {
		t.Fatalf("readiness names the path: %s", body)
	}
}

// TestGeoIPOffSkipsTheFile: with lookups off the file is not read and no
// geoip check is registered.
func TestGeoIPOffSkipsTheFile(t *testing.T) {
	a := mustNew(t, loadWith(t, map[string]string{
		"GEOIP_LOOKUP_ENABLED": "false", "GEOIP_LOCAL_DB_PATH": filepath.Join(t.TempDir(), "missing.mmdb"),
	}))
	t.Cleanup(a.stopWork)
	if st := a.geo.Status(); st.Configured || st.Error != "" {
		t.Fatalf("geo status = %+v", st)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health/ready", nil))
	if strings.Contains(rec.Body.String(), "geoip") {
		t.Fatalf("ready = %s", rec.Body)
	}
}

// TestStartSendsNoGeoIPRequest: configured providers are not asked at
// start (v3 looked up 8.8.8.8 at boot); only real lookups reach them.
// A key file that cannot be used turns its provider off without showing
// the key.
func TestStartSendsNoGeoIPRequest(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("request at start: %s", r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	const canary = "tld-test-canary-0002" // stands in for an API key
	keyFile := filepath.Join(t.TempDir(), "ip2location.key")
	if err := os.WriteFile(keyFile, []byte(canary+" "+canary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	a, err := New(loadWith(t, map[string]string{
		"DASHBOARD_GEOIP_PROVIDERS":            "ipwhois=" + srv.URL + ",internetdata=" + srv.URL + ",ip2location=" + srv.URL,
		"DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE": keyFile,
	}), slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.stopWork)
	time.Sleep(200 * time.Millisecond)
	if n := requests.Load(); n != 0 {
		t.Fatalf("%d provider requests at start", n)
	}
	st := a.geo.Status()
	if len(st.Providers) != 2 || !strings.HasPrefix(st.Providers[0].Name, "ipwhois@") || !strings.HasPrefix(st.Providers[1].Name, "internetdata@") {
		t.Fatalf("providers = %+v, want ipwhois and internetdata (the key file has two words)", st.Providers)
	}
	if strings.Contains(logs.String(), canary) || !strings.Contains(logs.String(), "key file could not be read") {
		t.Fatalf("logs = %s", logs.String())
	}
}

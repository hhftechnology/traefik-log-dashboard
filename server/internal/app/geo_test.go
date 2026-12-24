package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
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

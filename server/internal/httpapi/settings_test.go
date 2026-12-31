package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
)

// fakeWeb stands in for package web: it answers every path with a marker
// so a test can tell the web app from the API.
var fakeWeb = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte("<html>web " + r.URL.Path + "</html>"))
})

func loadUI(t *testing.T, vars map[string]string) config.UISettings {
	t.Helper()
	c, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return c.UI()
}

func newWebHandler(t *testing.T, base string) http.Handler {
	t.Helper()
	var logs bytes.Buffer
	vars := map[string]string{}
	if base != "" {
		vars["DASHBOARD_BASE_PATH"] = base
	}
	return NewHandler(Options{
		Logger:       logging.New(&logs, slog.LevelDebug),
		MaxBodyBytes: 1024,
		UI:           loadUI(t, vars),
		Web:          fakeWeb,
	})
}

func TestUnknownAPIPathTypedError(t *testing.T) {
	cases := []struct{ base, path string }{
		{"", "/api/nope"},
		{"", "/api/v1/nope"},
		{"", "/api/v1/settings/client/extra"},
		{"/logs", "/api/nope"},
		{"/logs", "/api/v1/nope"},
		{"/logs", "/logs/api/nope"},
		{"/logs", "/logs/api/v1/nope"},
		{"/logs", "/logs/api/"},
	}
	for _, tc := range cases {
		t.Run(tc.base+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			newWebHandler(t, tc.base).ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != http.StatusNotFound {
				t.Fatalf("status %d, want 404; body %s", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), "<html") {
				t.Fatalf("an API path answered HTML: %s", w.Body)
			}
			if body := decodeError(t, w); body.Error != codeNotFound {
				t.Errorf("code %q, want not_found", body.Error)
			}
		})
	}
}

func TestWebMountOrder(t *testing.T) {
	cases := []struct {
		base, path string
		web        bool
	}{
		{"", "/", true},
		{"", "/settings/alerts", true},
		{"", "/apis", true},
		{"/logs", "/logs/settings", true},
		{"/logs", "/", true}, // the web handler answers 404 outside its base
		{"/logs", "/api/v1/health/live", false},
		{"/logs", "/logs/api/v1/health/live", false},
	}
	for _, tc := range cases {
		t.Run(tc.base+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			newWebHandler(t, tc.base).ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if got := strings.HasPrefix(w.Body.String(), "<html>web "); got != tc.web {
				t.Errorf("served by web %v, want %v: %d %s", got, tc.web, w.Code, w.Body)
			}
			if w.Header().Get(RequestIDHeader) == "" {
				t.Error("no request ID: the web app is outside the middleware")
			}
		})
	}
}

func TestPrefixedAPIAnswersLikeRoot(t *testing.T) {
	h := newWebHandler(t, "/logs")
	for _, p := range []string{"/api/v1/health/live", "/logs/api/v1/health/live"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"ok"`) {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/logs/api/v1/health/live", nil))
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("prefixed 405: %d Allow %q", w.Code, w.Header().Get("Allow"))
	}
}

func TestNoWebAnswers404(t *testing.T) {
	var logs bytes.Buffer
	h := newTestHandler(t, &logs, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", w.Code)
	}
}

func TestGetClientSettings(t *testing.T) {
	h := newWebHandler(t, "/logs/")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/settings/client", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", cc)
	}
	if w.Header().Get(RequestIDHeader) == "" {
		t.Error("no X-Request-Id")
	}
	var s gen.ClientSettings
	dec := json.NewDecoder(w.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("not a ClientSettings: %v", err)
	}
	if s.BasePath != "/logs" || s.ApiVersion != APIVersion || s.RefreshIntervalMs != 5000 ||
		s.ParserTrendWindowMs != 30*60_000 || s.Appearance.Density != gen.Comfortable {
		t.Errorf("settings %+v", s)
	}
}

func TestClientSettingsHeldToContractBounds(t *testing.T) {
	s := ClientSettings(loadUI(t, map[string]string{
		"DASHBOARD_REFRESH_INTERVAL_MS":     "250",
		"DASHBOARD_MAX_LOGS_DISPLAY":        "5",
		"DASHBOARD_MAX_HISTORY_LOAD":        "10",
		"DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT": "200",
	}))
	if s.RefreshIntervalMs != 1000 || s.MaxLogRows != 100 || s.MaxHistoryRows != 100 || s.TopItems != 100 {
		t.Errorf("not held to the contract: %+v", s)
	}
	if n := len(HeldToContract(loadUI(t, map[string]string{"DASHBOARD_MAX_LOGS_DISPLAY": "5"}))); n != 1 {
		t.Errorf("HeldToContract named %d settings, want 1", n)
	}
	if n := len(HeldToContract(loadUI(t, nil))); n != 0 {
		t.Errorf("defaults are held to the contract: %d", n)
	}
	if !basePathPattern.MatchString(s.BasePath) {
		t.Errorf("basePath %q does not match the contract", s.BasePath)
	}
}

// basePathPattern is ClientSettings.basePath's pattern in the contract.
var basePathPattern = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*/?$`)

// TestRuntimeConfigHoldsContractNamesOnly: runtime-config.js carries the
// ClientSettings fields and no v3 name, which the web app would warn about.
func TestRuntimeConfigHoldsContractNamesOnly(t *testing.T) {
	cfg, err := RuntimeConfig(loadUI(t, map[string]string{"DASHBOARD_BASE_PATH": "/tld", "DASHBOARD_MAX_LOGS_DISPLAY": "50"}))
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"basePath": "/tld", "maxLogRows": float64(100), "apiVersion": APIVersion,
	} {
		if cfg[k] != want {
			t.Errorf("%s = %#v, want %#v", k, cfg[k], want)
		}
	}
	typ := reflect.TypeFor[gen.ClientSettings]()
	known := map[string]bool{}
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		known[name] = true
	}
	for k := range cfg {
		if !known[k] {
			t.Errorf("%s is not a ClientSettings field", k)
		}
	}
}

func TestAPIVersionMatchesContract(t *testing.T) {
	b, err := os.ReadFile("../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^info:\n(?:  .*\n)*?  version: (\S+)`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no info.version in the contract")
	}
	if string(m[1]) != APIVersion {
		t.Errorf("APIVersion %q, contract %q", APIVersion, m[1])
	}
}

// features.geography is on only with GeoIP on and a local database file set:
// the summaries place requests by country from that file alone (T14.4).
func TestClientSettingsGeographyFeature(t *testing.T) {
	cases := []struct {
		name string
		vars map[string]string
		want bool
	}{
		{"defaults: no file", nil, false},
		{"file set", map[string]string{"DASHBOARD_GEOIP_LOCAL_DB_PATH": "/data/geoip/city.mmdb"}, true},
		{"v3 file name", map[string]string{"GEOIP_LOCAL_DB_PATH": "/data/geoip/city.mmdb"}, true},
		{"file set, lookups off", map[string]string{"DASHBOARD_GEOIP_LOCAL_DB_PATH": "/data/geoip/city.mmdb", "DASHBOARD_GEOIP_ENABLED": "false"}, false},
		{"remote providers only", map[string]string{"DASHBOARD_GEOIP_PROVIDERS": "ipwhois"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := ClientSettings(loadUI(t, tc.vars))
			if s.Features.Geography != tc.want {
				t.Errorf("features.geography = %v, want %v", s.Features.Geography, tc.want)
			}
			if !s.Features.SystemMonitoring || !s.Features.Alerts {
				t.Errorf("host resources and alerts must be on: %+v", s.Features)
			}
		})
	}
	cfg, err := RuntimeConfig(loadUI(t, map[string]string{"DASHBOARD_GEOIP_LOCAL_DB_PATH": "/data/geoip/city.mmdb"}))
	if err != nil {
		t.Fatal(err)
	}
	if f, _ := cfg["features"].(map[string]any); f["geography"] != true {
		t.Errorf("runtime config features = %v, want geography true", cfg["features"])
	}
}

func TestClientSettingsMap(t *testing.T) {
	def := ClientSettings(loadUI(t, nil)).Map
	if !def.Enabled || def.LightStyleUrl != config.DefaultMapStyleLight || def.DarkStyleUrl != config.DefaultMapStyleDark || def.Attribution != config.DefaultMapAttribution {
		t.Errorf("default map = %+v", def)
	}
	own := ClientSettings(loadUI(t, map[string]string{
		"DASHBOARD_MAP_STYLE_LIGHT": "https://maps.example.test/light.json",
		"DASHBOARD_MAP_STYLE_DARK":  "http://10.0.0.2:8080/dark.json",
	})).Map
	if own.LightStyleUrl != "https://maps.example.test/light.json" || own.DarkStyleUrl != "http://10.0.0.2:8080/dark.json" || own.Attribution != "" {
		t.Errorf("own styles = %+v; the OpenFreeMap credit must not follow other styles", own)
	}
	credited := ClientSettings(loadUI(t, map[string]string{"DASHBOARD_MAP_ATTRIBUTION": "Example Maps", "DASHBOARD_MAP_ENABLED": "false"})).Map
	if credited.Enabled || credited.Attribution != "Example Maps" {
		t.Errorf("configured map = %+v", credited)
	}
	cfg, err := RuntimeConfig(loadUI(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := cfg["map"].(map[string]any); m["lightStyleUrl"] != config.DefaultMapStyleLight {
		t.Errorf("runtime config map = %v", cfg["map"])
	}
}

// TestClientSettingsCountryOutlines (T18.4): the outline prototype is off
// unless DASHBOARD_COUNTRY_OUTLINES turns it on.
func TestClientSettingsCountryOutlines(t *testing.T) {
	if ClientSettings(loadUI(t, nil)).Features.CountryOutlines {
		t.Error("country outlines on by default")
	}
	if !ClientSettings(loadUI(t, map[string]string{"DASHBOARD_COUNTRY_OUTLINES": "true"})).Features.CountryOutlines {
		t.Error("DASHBOARD_COUNTRY_OUTLINES=true left country outlines off")
	}
}

func TestMapSettingsRefuseBadValues(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"relative style":     {"DASHBOARD_MAP_STYLE_LIGHT": "/styles/light.json"},
		"other scheme":       {"DASHBOARD_MAP_STYLE_DARK": "javascript:alert(1)"},
		"user in URL":        {"DASHBOARD_MAP_STYLE_DARK": "https://user:secret@maps.example.test/dark.json"},
		"control character":  {"DASHBOARD_MAP_ATTRIBUTION": "Example\nMaps"},
		"not a boolean":      {"DASHBOARD_MAP_ENABLED": "sometimes"},
		"attribution length": {"DASHBOARD_MAP_ATTRIBUTION": strings.Repeat("a", 513)},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok }); err == nil {
				t.Errorf("%v accepted", vars)
			}
		})
	}
}

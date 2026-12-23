package config

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// env turns a map into the lookup function Load takes.
func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestConfigLoad(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		c, err := Load(env(nil))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := c.ListenAddr(); got != ":3000" {
			t.Errorf("ListenAddr = %q, want :3000", got)
		}
		if got := c.DataDir(); got != "/data" {
			t.Errorf("DataDir = %q, want /data", got)
		}
		if got := c.StateDir(); got != "/data/v4/dashboard" {
			t.Errorf("StateDir = %q, want /data/v4/dashboard", got)
		}
		if got := c.LogLevel().String(); got != "INFO" {
			t.Errorf("LogLevel = %q, want INFO", got)
		}
		if got := c.ShutdownTimeout(); got != 15*time.Second {
			t.Errorf("ShutdownTimeout = %v, want 15s", got)
		}
		if got := c.MaxRequestBodyBytes(); got != 1<<20 {
			t.Errorf("MaxRequestBodyBytes = %d, want 1 MiB", got)
		}
		assertUI(t, c.UI(), UISettings{
			ShowDemoPage:               true,
			RefreshIntervalMs:          5000,
			MaxLogsDisplay:             1000,
			MaxHistoryLoad:             5000,
			TrafficTopItemsLimit:       10,
			ParserTrendWindowMinutes:   30,
			HideInternalTrafficDefault: true,
			InternalNoisePathPrefixes: []string{
				"/api/v1/", "/api/system/resources", "/api/logs/status",
				"/api/location", "/api/dashboard/agents/check-status",
			},
			InternalNoiseServicePatterns: []string{
				"dashboard", "agent", "traefik-log-dashboard", "log-dashboard",
			},
		})
		if w := c.Warnings(); len(w) != 0 {
			t.Errorf("Warnings = %v, want none", w)
		}
	})

	// Each legacy name, set alone, gives the same value as its v4 name.
	aliases := []struct {
		name  string
		value string
		get   func(Config) any
		want  any
	}{
		{"PORT", "8080", func(c Config) any { return c.ListenAddr() }, ":8080"},
		{"DATA_DIR", "/srv/tld", func(c Config) any { return c.DataDir() }, "/srv/tld"},
		{"DATA_DIR", "/srv/tld", func(c Config) any { return c.StateDir() }, "/srv/tld/v4/dashboard"},
		{"BASE_PATH", "/logs", func(c Config) any { return c.UI().BasePath }, "/logs"},
		{"VITE_BASE_PATH", "/logs", func(c Config) any { return c.UI().BasePath }, "/logs"},
		{"BASE_DOMAIN", "example.test", func(c Config) any { return c.UI().BaseDomain }, "example.test"},
		{"VITE_BASE_DOMAIN", "example.test", func(c Config) any { return c.UI().BaseDomain }, "example.test"},
		{"SHOW_DEMO_PAGE", "off", func(c Config) any { return c.UI().ShowDemoPage }, false},
		{"REFRESH_INTERVAL_MS", "2500", func(c Config) any { return c.UI().RefreshIntervalMs }, int64(2500)},
		{"MAX_LOGS_DISPLAY", "300", func(c Config) any { return c.UI().MaxLogsDisplay }, int64(300)},
		{"MAX_HISTORY_LOAD", "900", func(c Config) any { return c.UI().MaxHistoryLoad }, int64(900)},
	}
	for _, tc := range aliases {
		t.Run("alias "+tc.name, func(t *testing.T) {
			c, err := Load(env(map[string]string{tc.name: tc.value}))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := tc.get(c); got != tc.want {
				t.Errorf("%s=%s gave %v, want %v", tc.name, tc.value, got, tc.want)
			}
		})
	}

	t.Run("v4 name wins over legacy name", func(t *testing.T) {
		c, err := Load(env(map[string]string{
			"DASHBOARD_LISTEN_ADDR":    "127.0.0.1:9000",
			"PORT":                     "8080",
			"DASHBOARD_BASE_PATH":      "/v4",
			"BASE_PATH":                "/v3",
			"DASHBOARD_SHOW_DEMO_PAGE": "no",
			"SHOW_DEMO_PAGE":           "yes",
		}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if c.ListenAddr() != "127.0.0.1:9000" || c.UI().BasePath != "/v4" || c.UI().ShowDemoPage {
			t.Errorf("got %q %q %v", c.ListenAddr(), c.UI().BasePath, c.UI().ShowDemoPage)
		}
	})

	t.Run("every v4 name", func(t *testing.T) {
		c, err := Load(env(map[string]string{
			"DASHBOARD_LISTEN_ADDR":                     ":4000",
			"DASHBOARD_DATA_DIR":                        "/var/lib/tld",
			"DASHBOARD_STATE_DIR":                       "/var/lib/tld-v4/",
			"DASHBOARD_LOG_LEVEL":                       "debug",
			"DASHBOARD_SHUTDOWN_TIMEOUT":                "3s",
			"DASHBOARD_MAX_REQUEST_BODY_BYTES":          "2048",
			"DASHBOARD_BASE_PATH":                       "/tld/",
			"DASHBOARD_BASE_DOMAIN":                     "logs.example.test",
			"DASHBOARD_SHOW_DEMO_PAGE":                  "false",
			"DASHBOARD_SKIP_INTRO":                      "1",
			"DASHBOARD_REFRESH_INTERVAL_MS":             "1000",
			"DASHBOARD_MAX_LOGS_DISPLAY":                "50",
			"DASHBOARD_MAX_HISTORY_LOAD":                "60",
			"DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT":         "200",
			"DASHBOARD_PARSER_TREND_WINDOW_MINUTES":     "15",
			"DASHBOARD_AGENTS_ENV_ONLY":                 "on",
			"DASHBOARD_HIDE_INTERNAL_TRAFFIC_DEFAULT":   "0",
			"DASHBOARD_INTERNAL_NOISE_PATH_PREFIXES":    " /a , ,/b ",
			"DASHBOARD_INTERNAL_NOISE_SERVICE_PATTERNS": "svc",
		}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if c.ListenAddr() != ":4000" || c.DataDir() != "/var/lib/tld" || c.LogLevel().String() != "DEBUG" ||
			c.ShutdownTimeout() != 3*time.Second || c.MaxRequestBodyBytes() != 2048 {
			t.Errorf("server fields: %q %q %v %v %d", c.ListenAddr(), c.DataDir(), c.LogLevel(), c.ShutdownTimeout(), c.MaxRequestBodyBytes())
		}
		if got := c.StateDir(); got != "/var/lib/tld-v4" {
			t.Errorf("StateDir = %q, want /var/lib/tld-v4", got)
		}
		assertUI(t, c.UI(), UISettings{
			BasePath:                     "/tld",
			BaseDomain:                   "logs.example.test",
			ShowDemoPage:                 false,
			SkipIntroPage:                true,
			RefreshIntervalMs:            1000,
			MaxLogsDisplay:               50,
			MaxHistoryLoad:               60,
			TrafficTopItemsLimit:         200,
			ParserTrendWindowMinutes:     15,
			AgentsEnvOnly:                true,
			HideInternalTrafficDefault:   false,
			InternalNoisePathPrefixes:    []string{"/a", "/b"},
			InternalNoiseServicePatterns: []string{"svc"},
		})
	})

	t.Run("invalid values rejected with field name", func(t *testing.T) {
		names := map[string]string{
			"PORT":                                  "70000",
			"DASHBOARD_LOG_LEVEL":                   "loud",
			"DASHBOARD_SHUTDOWN_TIMEOUT":            "-1s",
			"DASHBOARD_MAX_REQUEST_BODY_BYTES":      "lots",
			"DASHBOARD_BASE_PATH":                   "no-slash",
			"DASHBOARD_SHOW_DEMO_PAGE":              "maybe",
			"DASHBOARD_REFRESH_INTERVAL_MS":         "0",
			"DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT":     "500",
			"DASHBOARD_PARSER_TREND_WINDOW_MINUTES": "5",
			"DASHBOARD_STATE_DIR":                   "relative/state",
		}
		_, err := Load(env(names))
		if err == nil {
			t.Fatal("Load accepted invalid values")
		}
		var fe *FieldError
		if !errors.As(err, &fe) {
			t.Fatalf("error %v holds no FieldError", err)
		}
		for name := range names {
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error does not name %s:\n%v", name, err)
			}
		}
	})

	t.Run("empty value means unset", func(t *testing.T) {
		c, err := Load(env(map[string]string{"DASHBOARD_LISTEN_ADDR": "", "PORT": "8081"}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if c.ListenAddr() != ":8081" {
			t.Errorf("ListenAddr = %q", c.ListenAddr())
		}
	})

	t.Run("retired settings warn", func(t *testing.T) {
		c, err := Load(env(map[string]string{"UI_DENSITY": "compact", "DASHBOARD_DENSITY": "compact"}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		w := c.Warnings()
		if len(w) != 2 || !strings.Contains(w[0], "DASHBOARD_DENSITY") || !strings.Contains(w[1], "UI_DENSITY") {
			t.Errorf("Warnings = %v", w)
		}
	})

	t.Run("immutability", func(t *testing.T) {
		c, err := Load(env(map[string]string{"UI_DENSITY": "compact"}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		ui := c.UI()
		ui.BasePath = "/changed"
		ui.InternalNoisePathPrefixes[0] = "/changed"
		ui.InternalNoiseServicePatterns[0] = "changed"
		c.Warnings()[0] = "changed"
		again := c.UI()
		if again.BasePath != "" || again.InternalNoisePathPrefixes[0] == "/changed" ||
			again.InternalNoiseServicePatterns[0] == "changed" || c.Warnings()[0] == "changed" {
			t.Errorf("Config changed through a returned copy: %+v %v", again, c.Warnings())
		}
	})
}

func assertUI(t *testing.T, got, want UISettings) {
	t.Helper()
	if !slices.Equal(got.InternalNoisePathPrefixes, want.InternalNoisePathPrefixes) {
		t.Errorf("InternalNoisePathPrefixes = %q, want %q", got.InternalNoisePathPrefixes, want.InternalNoisePathPrefixes)
	}
	if !slices.Equal(got.InternalNoiseServicePatterns, want.InternalNoiseServicePatterns) {
		t.Errorf("InternalNoiseServicePatterns = %q, want %q", got.InternalNoiseServicePatterns, want.InternalNoiseServicePatterns)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UI = %+v\nwant %+v", got, want)
	}
}

func TestBasePath(t *testing.T) {
	cases := []struct {
		value, want string
		ok          bool
	}{
		{"/", "", true},
		{"/logs", "/logs", true},
		{"/logs/", "/logs", true},
		{"/tld/v4/", "/tld/v4", true},
		{"/a.b_c~d-e", "/a.b_c~d-e", true},
		{"logs", "", false},
		{"/logs//x", "", false},
		{"/logs/../x", "", false},
		{"/./x", "", false},
		{"/a b", "", false},
		{"/a?b", "", false},
		{"/a#b", "", false},
		{`/a"b`, "", false},
		{"/a<b", "", false},
		{"/é", "", false},
		{"/api", "", false},
		{"/api/", "", false},
		{"/api/v1", "", false},
		{"/apis", "/apis", true},
	}
	for _, c := range cases {
		cfg, err := Load(env(map[string]string{"DASHBOARD_BASE_PATH": c.value}))
		if (err == nil) != c.ok {
			t.Errorf("%q: err %v, want ok %v", c.value, err, c.ok)
			continue
		}
		if c.ok && cfg.UI().BasePath != c.want {
			t.Errorf("%q: BasePath %q, want %q", c.value, cfg.UI().BasePath, c.want)
		}
	}
}

func TestWebDir(t *testing.T) {
	for value, want := range map[string]string{"": "/app/web", "../dashboard/dist": "../dashboard/dist", "off": "", "OFF": ""} {
		vars := map[string]string{}
		if value != "" {
			vars["DASHBOARD_WEB_DIR"] = value
		}
		cfg, err := Load(env(vars))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.WebDir() != want {
			t.Errorf("%q: WebDir %q, want %q", value, cfg.WebDir(), want)
		}
	}
}

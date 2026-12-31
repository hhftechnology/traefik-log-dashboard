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
			Map: MapSettings{Enabled: true, LightStyleURL: DefaultMapStyleLight, DarkStyleURL: DefaultMapStyleDark, Attribution: DefaultMapAttribution},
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
			"DASHBOARD_MAP_ENABLED":                     "false",
			"DASHBOARD_MAP_STYLE_LIGHT":                 "https://maps.example.test/light.json",
			"DASHBOARD_MAP_STYLE_DARK":                  "https://maps.example.test/dark.json",
			"DASHBOARD_MAP_ATTRIBUTION":                 "Example Maps",
			"DASHBOARD_COUNTRY_OUTLINES":                "true",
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
			Map:                          MapSettings{LightStyleURL: "https://maps.example.test/light.json", DarkStyleURL: "https://maps.example.test/dark.json", Attribution: "Example Maps"},
			CountryOutlines:              true,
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

	t.Run("retired alert settings warn", func(t *testing.T) {
		c, err := Load(env(map[string]string{"ALERTS_API_KEY": "synthetic-key", "ALERT_SCHEDULER_INTERVAL_MS": "60000",
			"ALERT_FETCH_LINES": "5000"}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		w := strings.Join(c.Warnings(), "\n")
		for _, name := range []string{"ALERTS_API_KEY", "ALERT_SCHEDULER_INTERVAL_MS", "ALERT_FETCH_LINES"} {
			if !strings.Contains(w, name) {
				t.Errorf("no warning for %s: %v", name, c.Warnings())
			}
		}
		if strings.Contains(w, "synthetic-key") {
			t.Error("a warning shows the retired key's value")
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

func TestConfigAgentAndStream(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		c, err := Load(env(nil))
		if err != nil {
			t.Fatal(err)
		}
		a := c.Agent()
		if a.Configured() || a.ID != "agent-1" || a.ConnectTimeout != 5*time.Second || a.StreamIdleTimeout != 30*time.Second {
			t.Errorf("Agent = %+v", a)
		}
		if c.StreamMaxDuration() != 30*time.Minute {
			t.Errorf("StreamMaxDuration = %v", c.StreamMaxDuration())
		}
	})
	t.Run("set", func(t *testing.T) {
		c, err := Load(env(map[string]string{
			"DASHBOARD_AGENT_URL":             "https://agent.example.test:5000",
			"DASHBOARD_AGENT_TOKEN":           " secret ",
			"DASHBOARD_AGENT_ID":              "edge_1",
			"DASHBOARD_AGENT_CONNECT_TIMEOUT": "2s",
			"DASHBOARD_STREAM_IDLE_TIMEOUT":   "45s",
			"DASHBOARD_STREAM_MAX_DURATION":   "1h",
		}))
		if err != nil {
			t.Fatal(err)
		}
		want := AgentSettings{URL: "https://agent.example.test:5000", Token: "secret", ID: "edge_1",
			ConnectTimeout: 2 * time.Second, StreamIdleTimeout: 45 * time.Second}
		if c.Agent() != want || !c.Agent().Configured() || c.StreamMaxDuration() != time.Hour {
			t.Errorf("Agent = %+v, StreamMaxDuration = %v", c.Agent(), c.StreamMaxDuration())
		}
	})
	t.Run("invalid", func(t *testing.T) {
		for name, vars := range map[string]map[string]string{
			"DASHBOARD_AGENT_URL":             {"DASHBOARD_AGENT_URL": "agent:5000"},
			"DASHBOARD_AGENT_ID":              {"DASHBOARD_AGENT_ID": "-x"},
			"DASHBOARD_AGENT_TOKEN":           {"DASHBOARD_AGENT_TOKEN": "orphan-token"},
			"DASHBOARD_AGENT_CONNECT_TIMEOUT": {"DASHBOARD_AGENT_CONNECT_TIMEOUT": "2m"},
			"DASHBOARD_STREAM_IDLE_TIMEOUT":   {"DASHBOARD_STREAM_IDLE_TIMEOUT": "10ms"},
			"DASHBOARD_STREAM_MAX_DURATION":   {"DASHBOARD_STREAM_MAX_DURATION": "48h"},
		} {
			_, err := Load(env(vars))
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%v: err = %v, want one naming %s", vars, err, name)
			}
			if err != nil && strings.Contains(err.Error(), "orphan-token") {
				t.Errorf("the error shows the token: %v", err)
			}
		}
	})
	t.Run("credentials in the URL are refused and not echoed", func(t *testing.T) {
		for _, u := range []string{"http://user:hunter2@agent:5000", "http://agent:5000/?token=hunter2", "http://agent/#hunter2"} {
			_, err := Load(env(map[string]string{"DASHBOARD_AGENT_URL": u}))
			if err == nil {
				t.Fatalf("%s accepted", u)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the error shows the password: %v", err)
			}
		}
	})
}

func TestStoreSettings(t *testing.T) {
	t.Run("defaults to sqlite with no database", func(t *testing.T) {
		c, err := Load(env(nil))
		if err != nil {
			t.Fatal(err)
		}
		s := c.Store()
		if s.Engine != StoreSQLite || s.DatabaseURL != "" || s.DatabaseURLFile != "" || s.Schema != "public" ||
			s.MaxConns != 10 || s.ConnectTimeout != 10*time.Second || s.StatementTimeout != 30*time.Second ||
			s.StartupTimeout != time.Minute {
			t.Fatalf("Store = %+v", s)
		}
	})
	t.Run("postgres with a URL", func(t *testing.T) {
		c, err := Load(env(map[string]string{
			"DASHBOARD_STORE":                      "PostgreS",
			"DASHBOARD_DATABASE_URL":               "postgres://u:p@db/tld",
			"DASHBOARD_DATABASE_SCHEMA":            "tld_v4",
			"DASHBOARD_DATABASE_MAX_CONNS":         "4",
			"DASHBOARD_DATABASE_STARTUP_TIMEOUT":   "5s",
			"DASHBOARD_DATABASE_STATEMENT_TIMEOUT": "2s",
		}))
		if err != nil {
			t.Fatal(err)
		}
		s := c.Store()
		if s.Engine != StorePostgres || s.DatabaseURL != "postgres://u:p@db/tld" || s.Schema != "tld_v4" ||
			s.MaxConns != 4 || s.StartupTimeout != 5*time.Second || s.StatementTimeout != 2*time.Second {
			t.Fatalf("Store = %+v", s)
		}
	})
	t.Run("postgres with a URL file", func(t *testing.T) {
		c, err := Load(env(map[string]string{"DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL_FILE": "/run/secrets/db"}))
		if err != nil || c.Store().DatabaseURLFile != "/run/secrets/db" {
			t.Fatalf("Store = %+v, err = %v", c.Store(), err)
		}
	})
	for _, tc := range []struct {
		name    string
		env     map[string]string
		varName string
	}{
		{"URL while sqlite", map[string]string{"DASHBOARD_DATABASE_URL": "postgres://u:secret-pw@db/x"}, "DASHBOARD_DATABASE_URL"},
		{"URL file while sqlite", map[string]string{"DASHBOARD_STORE": "sqlite", "DASHBOARD_DATABASE_URL_FILE": "/run/secrets/db"}, "DASHBOARD_DATABASE_URL_FILE"},
		{"postgres without URL", map[string]string{"DASHBOARD_STORE": "postgres"}, "DASHBOARD_STORE"},
		{"unknown engine", map[string]string{"DASHBOARD_STORE": "mysql"}, "DASHBOARD_STORE"},
		{"relative URL file", map[string]string{"DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL_FILE": "db.url"}, "DASHBOARD_DATABASE_URL_FILE"},
		{"bad schema", map[string]string{"DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL": "postgres://db/x", "DASHBOARD_DATABASE_SCHEMA": "pg_catalog"}, "DASHBOARD_DATABASE_SCHEMA"},
		{"zero connections", map[string]string{"DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL": "postgres://db/x", "DASHBOARD_DATABASE_MAX_CONNS": "0"}, "DASHBOARD_DATABASE_MAX_CONNS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(env(tc.env))
			var fe *FieldError
			if !errors.As(err, &fe) || fe.Name != tc.varName {
				t.Fatalf("err = %v, want a FieldError for %s", err, tc.varName)
			}
			if strings.Contains(err.Error(), "secret-pw") {
				t.Fatalf("error shows the URL's password: %v", err)
			}
		})
	}
}

func TestSecretKeyFile(t *testing.T) {
	c, err := Load(env(map[string]string{}))
	if err != nil || c.SecretKeyFile() != "" {
		t.Fatalf("default = %q, %v; want none", c.SecretKeyFile(), err)
	}
	c, err = Load(env(map[string]string{"DASHBOARD_SECRET_KEY_FILE": "/run/secrets/tld//key"}))
	if err != nil || c.SecretKeyFile() != "/run/secrets/tld/key" {
		t.Fatalf("absolute path = %q, %v", c.SecretKeyFile(), err)
	}
	_, err = Load(env(map[string]string{"DASHBOARD_SECRET_KEY_FILE": "secrets/key"}))
	if err == nil || !strings.Contains(err.Error(), "DASHBOARD_SECRET_KEY_FILE") {
		t.Fatalf("relative path = %v, want an error naming the variable", err)
	}
}

func TestUpdateChecks(t *testing.T) {
	c, err := Load(env(map[string]string{}))
	if err != nil || !c.UpdateChecks() {
		t.Fatalf("default = %v, %v; want on", c.UpdateChecks(), err)
	}
	for v, want := range map[string]bool{"off": false, "on": true, "false": false, "0": false, "true": true} {
		c, err := Load(env(map[string]string{"DASHBOARD_UPDATE_CHECKS": v}))
		if err != nil || c.UpdateChecks() != want {
			t.Fatalf("%q = %v, %v; want %v", v, c.UpdateChecks(), err, want)
		}
	}
	_, err = Load(env(map[string]string{"DASHBOARD_UPDATE_CHECKS": "sometimes"}))
	if err == nil || !strings.Contains(err.Error(), "DASHBOARD_UPDATE_CHECKS") {
		t.Fatalf("bad value = %v, want an error naming the variable", err)
	}
}

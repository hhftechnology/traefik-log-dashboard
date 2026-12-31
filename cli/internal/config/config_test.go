package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadReadsTheEnvironment(t *testing.T) {
	for k, v := range map[string]string{
		"AGENT_URL": "http://agent.test:5000", "REFRESH_INTERVAL": "10s", "REQUEST_TIMEOUT": "4s", "MAX_LOGS": "250",
		"DEMO_MODE": "true", "SYSTEM_MONITORING": "false", "ERROR_LOG_PATH": "/logs/traefik.log",
	} {
		t.Setenv(k, v)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AgentURL != "http://agent.test:5000" || cfg.RefreshInterval != 10*time.Second || cfg.RequestTimeout != 4*time.Second ||
		cfg.MaxLogs != 250 || !cfg.DemoMode || cfg.SystemMonitoring || !cfg.ErrorLogSet {
		t.Errorf("config %+v", cfg)
	}
}

// A display setting that can't be read falls back to its default; a
// request timeout that can't be read is refused.
func TestLoadUnreadableValues(t *testing.T) {
	t.Setenv("REFRESH_INTERVAL", "often")
	t.Setenv("MAX_LOGS", "many")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RefreshInterval != 2*time.Second || cfg.MaxLogs != 1000 || cfg.RequestTimeout != 1500*time.Millisecond {
		t.Errorf("defaults %+v", cfg)
	}
	t.Setenv("REQUEST_TIMEOUT", "soon")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), `REQUEST_TIMEOUT "soon"`) {
		t.Errorf("got %v, want REQUEST_TIMEOUT refused", err)
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*Config)
		want string
	}{
		{"valid", func(*Config) {}, ""},
		{"no agent", func(c *Config) { c.AgentURL = "" }, "agent URL cannot be empty"},
		{"refresh", func(c *Config) { c.RefreshInterval = time.Millisecond }, "at least 1 second"},
		{"max logs", func(c *Config) { c.MaxLogs = 0 }, "max logs"},
		{"timeout", func(c *Config) { c.RequestTimeout = c.RefreshInterval }, "below the refresh interval"},
		{"two tokens", func(c *Config) { c.AuthToken, c.TokenFile = "a", "b" }, "not both"},
		{"proxy user alone", func(c *Config) { c.ProxyUser = "u" }, "or neither"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{AgentURL: "http://a.test", RefreshInterval: 2 * time.Second, RequestTimeout: time.Second, MaxLogs: 1}
			tc.set(c)
			err := c.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// A secret file that can't be used is named; its content never is.
func TestReadSecrets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good", " value-1 \n")
	c := &Config{TokenFile: good, ProxyPasswordFile: good}
	if err := c.ReadSecrets(); err != nil || c.AuthToken != "value-1" || c.ProxyPassword != "value-1" {
		t.Fatalf("got %q, %q, %v", c.AuthToken, c.ProxyPassword, err)
	}
	long := strings.Repeat("s", maxSecretBytes+1)
	for name, tc := range map[string]struct{ path, want string }{
		"missing":   {filepath.Join(dir, "none"), "no such file"},
		"directory": {dir, "not a regular file"},
		"empty":     {write("empty", " \n"), "is empty"},
		"too long":  {write("long", long), "longer than 1024 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, c := range []*Config{{TokenFile: tc.path}, {ProxyPasswordFile: tc.path}} {
				err := c.ReadSecrets()
				if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), long) {
					t.Fatalf("got %v, want an error containing %q", err, tc.want)
				}
			}
		})
	}
}

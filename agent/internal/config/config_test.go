package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckpointSettings(t *testing.T) {
	t.Setenv("POSITION_FILE", "/data/.position")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_STATE_DIR", "")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL", "")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_SHUTDOWN_TIMEOUT", "")
	cfg := Load()
	if cfg.CheckpointFlushInterval != time.Second || cfg.ShutdownTimeout != 10*time.Second {
		t.Fatalf("defaults %v and %v, want 1s and 10s", cfg.CheckpointFlushInterval, cfg.ShutdownTimeout)
	}
	if want := filepath.Join("/data", "v4", "agent", "checkpoints.json"); cfg.CheckpointFile != want {
		t.Fatalf("CheckpointFile %s, want %s", cfg.CheckpointFile, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}

	for value, wantErr := range map[string]string{
		"250ms": "",
		"2s":    "",
		"5ms":   "between 10ms and 1m",
		"2m":    "between 10ms and 1m",
		"1":     "must be a duration",
		"soon":  "must be a duration",
	} {
		t.Setenv("TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL", value)
		err := Load().Validate()
		if wantErr == "" && err != nil || wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)) {
			t.Errorf("flush interval %q: %v, want %q", value, err, wantErr)
		}
	}
	t.Setenv("TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL", "")
	for value, ok := range map[string]bool{"30s": true, "500ms": false, "10m": false} {
		t.Setenv("TRAEFIK_LOG_DASHBOARD_SHUTDOWN_TIMEOUT", value)
		if err := Load().Validate(); (err == nil) != ok {
			t.Errorf("shutdown timeout %q: %v", value, err)
		}
	}
}

func TestFollowSettings(t *testing.T) {
	for _, k := range []string{"POLL_INTERVAL", "DRAIN_TIMEOUT", "MAX_FOLLOWED_FILES", "READ_COMPRESSED", "ACCESS_PATH"} {
		t.Setenv("TRAEFIK_LOG_DASHBOARD_"+k, "")
	}
	cfg := Load()
	if cfg.FollowPollInterval != 500*time.Millisecond || cfg.FollowDrainTimeout != 5*time.Second || cfg.FollowMaxFiles != 32 || cfg.ReadCompressed {
		t.Fatalf("defaults %v, %v, %d, %v", cfg.FollowPollInterval, cfg.FollowDrainTimeout, cfg.FollowMaxFiles, cfg.ReadCompressed)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}
	if got := cfg.AccessPaths(); len(got) != 1 || got[0] != "/var/log/traefik/access.log" {
		t.Fatalf("AccessPaths() = %q", got)
	}
	t.Setenv("TRAEFIK_LOG_DASHBOARD_ACCESS_PATH", " /logs/a.log, ,/logs/b ")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_READ_COMPRESSED", "true")
	cfg = Load()
	if got := cfg.AccessPaths(); len(got) != 2 || got[0] != "/logs/a.log" || got[1] != "/logs/b" || !cfg.ReadCompressed {
		t.Fatalf("AccessPaths() = %q, ReadCompressed %v", got, cfg.ReadCompressed)
	}

	cases := []struct{ key, value, wantErr string }{
		{"POLL_INTERVAL", "100ms", ""},
		{"POLL_INTERVAL", "5ms", "between 10ms and 1m"},
		{"POLL_INTERVAL", "often", "must be a duration"},
		{"DRAIN_TIMEOUT", "30s", ""},
		{"DRAIN_TIMEOUT", "50ms", "between 100ms and 5m"},
		{"DRAIN_TIMEOUT", "10m", "between 100ms and 5m"},
		{"MAX_FOLLOWED_FILES", "4", ""},
		{"MAX_FOLLOWED_FILES", "0", "between 1 and 1024"},
		{"MAX_FOLLOWED_FILES", "5000", "between 1 and 1024"},
		{"MAX_FOLLOWED_FILES", "many", "must be a whole number"},
	}
	for _, c := range cases {
		t.Setenv("TRAEFIK_LOG_DASHBOARD_"+c.key, c.value)
		err := Load().Validate()
		if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s=%q: %v, want %q", c.key, c.value, err, c.wantErr)
		}
		t.Setenv("TRAEFIK_LOG_DASHBOARD_"+c.key, "")
	}
}

func TestHistoryTailSetting(t *testing.T) {
	t.Setenv("TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS", "")
	if cfg := Load(); cfg.HistoryTailRecords != 5000 {
		t.Fatalf("default %d, want 5000", cfg.HistoryTailRecords)
	}
	for value, wantErr := range map[string]string{
		"0":     "",
		"50000": "",
		"-1":    "between 0 and 50000",
		"50001": "between 0 and 50000",
		"many":  "must be a whole number",
	} {
		t.Setenv("TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS", value)
		err := Load().Validate()
		if wantErr == "" && err != nil || wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr)) {
			t.Errorf("tail %q: %v, want %q", value, err, wantErr)
		}
	}
}

func TestAuthAndProxySettings(t *testing.T) {
	t.Setenv("TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE", "/run/secrets/agent-tokens")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED", "")
	t.Setenv("TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES", "10.0.0.0/8, 192.0.2.7, fd00::/8")
	c := Load()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.AuthTokensFile != "/run/secrets/agent-tokens" || c.AuthDisabled || len(c.TrustedProxies) != 3 || c.TrustedProxies[1].Bits() != 32 {
		t.Fatalf("got %+v", c)
	}
	for k, v := range map[string]string{
		"TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED":    "yes",
		"TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES":  "10.0.0.0/8,not-an-ip",
		"TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE": "relative/tokens",
	} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if err := Load().Validate(); err == nil || !strings.Contains(err.Error(), k) {
				t.Fatalf("%s=%q: %v", k, v, err)
			}
		})
	}
	t.Setenv("TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED", "TRUE")
	if !Load().AuthDisabled {
		t.Fatal("TRUE not read as true")
	}
}

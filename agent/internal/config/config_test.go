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

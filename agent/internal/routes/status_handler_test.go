package routes

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

// TestStatusReportsMigration checks that the status payload carries the
// migration flag, and the notice only when v3 data was found.
func TestStatusReportsMigration(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		h := NewHandler(&config.Config{AccessPath: t.TempDir(), ErrorPath: t.TempDir()}, nil)
		h.SetMigration(Migration{LegacyDetected: legacy, Notice: "notice text"})
		w := httptest.NewRecorder()
		h.HandleStatus(w, httptest.NewRequest("GET", "/api/logs/status", nil))
		var body map[string]any
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["legacy_detected"] != legacy {
			t.Errorf("legacy_detected = %v, want %v", body["legacy_detected"], legacy)
		}
		notice, ok := body["migration_notice"]
		if ok != legacy || (legacy && notice != "notice text") {
			t.Errorf("legacy %v: migration_notice = %v (present %v)", legacy, notice, ok)
		}
	}
}

// TestStatusReportsCheckpointCorrupt checks that a corrupt checkpoint file is
// reported as checkpoint_corrupt, without its path or contents, since the
// status endpoint needs no token.
func TestStatusReportsCheckpointCorrupt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, state.CheckpointFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{AccessPath: t.TempDir(), ErrorPath: t.TempDir(), StateDir: dir}
	sm, err := state.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sm.Close(context.Background()) })
	w := httptest.NewRecorder()
	NewHandler(cfg, sm).HandleStatus(w, httptest.NewRequest("GET", "/api/logs/status", nil))
	raw := w.Body.String()
	var body struct {
		Checkpoints *state.CheckpointStatus `json:"checkpoints"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if body.Checkpoints == nil || body.Checkpoints.State != state.CheckpointStateCorrupt {
		t.Fatalf("checkpoints = %+v, want state %s", body.Checkpoints, state.CheckpointStateCorrupt)
	}
	if strings.Contains(raw, dir) {
		t.Errorf("status payload leaks the state directory: %s", raw)
	}
}

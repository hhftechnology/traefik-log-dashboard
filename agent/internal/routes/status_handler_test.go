package routes

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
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

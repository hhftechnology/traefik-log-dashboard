package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/app"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

const settingsPath = "/api/v1/settings"

// settingsSite serves the runtime settings the way the dashboard does,
// with v3 data found at detected and the environment fixing fixed.
func settingsSite(t *testing.T, detected *time.Time, fixed ...string) *site {
	t.Helper()
	ui := config.UISettings{RefreshIntervalMs: 5000, MaxLogsDisplay: 1000, MaxHistoryLoad: 5000,
		TrafficTopItemsLimit: 10, ParserTrendWindowMinutes: 30}
	return newSite(t, siteOptions{settings: func(s store.Store) httpapi.SettingsService {
		return app.NewSettingsService(s.Settings(), ui, fixed,
			httpapi.Migration{LegacyDetected: detected != nil, DetectedAt: detected})
	}})
}

func settingsOf(t *testing.T, x *site, cookies []*http.Cookie) (int, gen.Settings) {
	t.Helper()
	w := x.do(t, http.MethodGet, settingsPath, nil, cookies)
	var out gen.Settings
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
	}
	return w.Code, out
}

// TestSettingsMigrationNotice (T08.1, T21.4): GET /settings carries the
// migration notice the web app's banner reads, an administrator's
// dismissal is kept for everyone, and the notice can't be brought back
// through the API.
func TestSettingsMigrationNotice(t *testing.T) {
	at := time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)
	x := settingsSite(t, &at)
	admin := x.signIn(t, adminName, adminPassword)

	code, got := settingsOf(t, x, admin)
	if code != http.StatusOK || !got.Migration.LegacyDetected || got.Migration.Dismissed {
		t.Fatalf("first read = %d %+v, want v3 data detected and the notice shown", code, got.Migration)
	}
	if v, err := got.Migration.DetectedAt.Get(); err != nil || !v.Time.Equal(at) {
		t.Fatalf("detectedAt = %v %v, want %v", v, err, at)
	}
	if got.Client.RefreshIntervalMs != 5000 || len(got.Fixed) != 0 {
		t.Fatalf("client = %+v fixed = %v", got.Client, got.Fixed)
	}

	w := x.do(t, http.MethodPatch, settingsPath, map[string]any{"migrationDismissed": true}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("dismiss = %d %s", w.Code, w.Body)
	}
	if _, got = settingsOf(t, x, admin); !got.Migration.Dismissed || !got.Migration.LegacyDetected {
		t.Fatalf("after dismissal = %+v, want dismissed with v3 data still reported", got.Migration)
	}
	if w := x.do(t, http.MethodPatch, settingsPath, map[string]any{"migrationDismissed": false}, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("undismiss = %d %s, want 400", w.Code, w.Body)
	}

	x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	if w := x.do(t, http.MethodPatch, settingsPath, map[string]any{"migrationDismissed": true}, viewer); w.Code != http.StatusForbidden {
		t.Fatalf("viewer dismiss = %d, want 403", w.Code)
	}
	if code, _ := settingsOf(t, x, nil); code != http.StatusUnauthorized {
		t.Fatalf("read without a session = %d, want 401", code)
	}
}

// TestSettingsNoLegacy: a fresh install reports no v3 data and a null
// detectedAt.
func TestSettingsNoLegacy(t *testing.T) {
	x := settingsSite(t, nil)
	admin := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodGet, settingsPath, nil, admin)
	var raw struct {
		Migration map[string]any `json:"migration"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || w.Code != http.StatusOK {
		t.Fatalf("read = %d %s %v", w.Code, w.Body, err)
	}
	if raw.Migration["legacyDetected"] != false || raw.Migration["dismissed"] != false || raw.Migration["detectedAt"] != nil {
		t.Fatalf("migration = %v, want nothing detected and detectedAt null", raw.Migration)
	}
}

// TestSettingsClientChanges: an administrator's change to the refresh
// interval reaches GET /settings/client, which the web app reads before
// sign-in; a value the environment sets answers 409 and changes nothing;
// out-of-range, empty and unknown bodies answer 400.
func TestSettingsClientChanges(t *testing.T) {
	x := settingsSite(t, nil, "maxLogRows")
	admin := x.signIn(t, adminName, adminPassword)

	w := x.do(t, http.MethodPatch, settingsPath, map[string]any{"refreshIntervalMs": 2000}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodGet, "/api/v1/settings/client", nil, nil)
	var client gen.ClientSettings
	if err := json.Unmarshal(w.Body.Bytes(), &client); err != nil || w.Code != http.StatusOK || client.RefreshIntervalMs != 2000 {
		t.Fatalf("client settings = %d %s %v, want refreshIntervalMs 2000", w.Code, w.Body, err)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("client Cache-Control = %q", got)
	}

	if w := x.do(t, http.MethodPatch, settingsPath, map[string]any{"maxLogRows": 500, "refreshIntervalMs": 3000}, admin); w.Code != http.StatusConflict {
		t.Fatalf("fixed value = %d %s, want 409", w.Code, w.Body)
	}
	code, got := settingsOf(t, x, admin)
	if code != http.StatusOK || got.Client.RefreshIntervalMs != 2000 || got.Client.MaxLogRows != 1000 || len(got.Fixed) != 1 || got.Fixed[0] != "maxLogRows" {
		t.Fatalf("after 409 = %d client %+v fixed %v, want nothing changed", code, got.Client, got.Fixed)
	}
	for name, body := range map[string]map[string]any{
		"empty":         {},
		"unknown field": {"density": "compact"},
		"below minimum": {"refreshIntervalMs": 999},
		"above maximum": {"refreshIntervalMs": 3_600_001},
	} {
		if w := x.do(t, http.MethodPatch, settingsPath, body, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, w.Code, w.Body)
		}
	}
}

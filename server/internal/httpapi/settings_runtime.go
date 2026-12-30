package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// Runtime settings routes as the generated server registers them.
const (
	getSettingsRoute       = http.MethodGet + " " + BaseURL + "/settings"
	updateSettingsRoute    = http.MethodPatch + " " + BaseURL + "/settings"
	getClientSettingsRoute = http.MethodGet + " " + BaseURL + "/settings/client"
)

// Migration is the migration notice's state: whether v3 data was found
// when the v4 state was first created (T08.1), when, and whether an
// administrator dismissed the notice. The dismissal is stored with the v4
// state, so it holds for every administrator and every later start.
type Migration struct {
	LegacyDetected bool
	DetectedAt     *time.Time
	Dismissed      bool
}

// ClientChange is a change to the web client settings an administrator
// may store; nil leaves a value as it is.
type ClientChange struct {
	RefreshIntervalMs *int64
	MaxLogRows        *int64
}

// SettingFixedError means an environment variable sets Field.
type SettingFixedError struct{ Field string }

func (e *SettingFixedError) Error() string { return e.Field + " is set by an environment variable" }

// SettingsService reads and changes the runtime settings: the web client
// settings with an administrator's stored changes, and the migration
// notice.
type SettingsService interface {
	// UI returns the configured web client settings with the stored
	// changes applied.
	UI(ctx context.Context) (config.UISettings, error)
	// Fixed names the client settings an environment variable sets.
	Fixed() []string
	Migration(ctx context.Context) (Migration, error)
	DismissMigration(ctx context.Context) error
	// UpdateClient returns a *SettingFixedError for a value the
	// environment sets, and stores nothing then.
	UpdateClient(ctx context.Context, c ClientChange) error
}

// SettingsProvider returns the settings service, or nil while the store
// has not opened: GET and PATCH /settings then answer 503, and GET
// /settings/client answers from the configuration alone.
type SettingsProvider func() SettingsService

type settingsHandlers struct {
	svc SettingsProvider
	ui  config.UISettings
	log *slog.Logger
}

func (h settingsHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		getSettingsRoute:       h.get,
		updateSettingsRoute:    h.update,
		getClientSettingsRoute: h.client,
	}
}

func (h settingsHandlers) service(w http.ResponseWriter, r *http.Request) SettingsService {
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("settings are not ready"))
	}
	return svc
}

// client answers GET /settings/client, open before sign-in, with the
// stored changes once the store is open.
func (h settingsHandlers) client(w http.ResponseWriter, r *http.Request) {
	ui := h.ui
	if svc := h.svc(); svc != nil {
		stored, err := svc.UI(r.Context())
		if err != nil {
			writeUnavailable(w, r, h.log, err)
			return
		}
		ui = stored
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ClientSettings(ui))
}

func (h settingsHandlers) get(w http.ResponseWriter, r *http.Request) {
	if svc := h.service(w, r); svc != nil {
		h.answer(w, r, svc)
	}
}

// Contract bounds of the client values PATCH /settings may change.
var (
	refreshBounds = [2]int64{1000, 3_600_000}
	maxRowsBounds = [2]int64{100, 100_000}
)

func (h settingsHandlers) update(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.SettingsUpdate
	if !decode(w, r, &body) {
		return
	}
	var c ClientChange
	var fields []string
	for _, f := range []struct {
		name   string
		in     *int
		bounds [2]int64
		out    **int64
	}{
		{"maxLogRows", body.MaxLogRows, maxRowsBounds, &c.MaxLogRows},
		{"refreshIntervalMs", body.RefreshIntervalMs, refreshBounds, &c.RefreshIntervalMs},
	} {
		if f.in == nil {
			continue
		}
		v := int64(*f.in)
		if v < f.bounds[0] || v > f.bounds[1] {
			invalidField(w, r, http.StatusBadRequest, f.name, "The value is outside the allowed range.")
			return
		}
		*f.out = &v
		fields = append(fields, f.name)
	}
	if body.MigrationDismissed != nil {
		if !*body.MigrationDismissed {
			invalidField(w, r, http.StatusBadRequest, "migrationDismissed", "The notice can only be dismissed.")
			return
		}
		fields = append(fields, "migrationDismissed")
	}
	if len(fields) == 0 {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.SettingsChanged, TargetID: "settings",
		Details: audit.Details{Fields: fields}})
	if c.MaxLogRows != nil || c.RefreshIntervalMs != nil {
		var fixed *SettingFixedError
		switch err := svc.UpdateClient(ctx, c); {
		case errors.As(err, &fixed):
			writeError(w, r, http.StatusConflict, codeConflict, "This value is set by an environment variable.", map[string]any{"field": fixed.Field})
			return
		case err != nil:
			writeUnavailable(w, r, h.log, err)
			return
		}
	}
	if body.MigrationDismissed != nil {
		if err := svc.DismissMigration(ctx); err != nil {
			writeUnavailable(w, r, h.log, err)
			return
		}
	}
	h.answer(w, r, svc)
}

func (h settingsHandlers) answer(w http.ResponseWriter, r *http.Request, svc SettingsService) {
	ui, err := svc.UI(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	m, err := svc.Migration(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	var out gen.Settings
	out.Client = ClientSettings(ui)
	out.Fixed = slices.Sorted(slices.Values(svc.Fixed()))
	if out.Fixed == nil {
		out.Fixed = []string{}
	}
	out.Migration.LegacyDetected = m.LegacyDetected
	out.Migration.Dismissed = m.Dismissed
	out.Migration.DetectedAt = nullNull[gen.Timestamp]()
	if m.DetectedAt != nil {
		out.Migration.DetectedAt = nullable.NewNullableWithValue(apitime.New(*m.DetectedAt))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

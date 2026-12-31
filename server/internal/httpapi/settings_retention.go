package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Retention routes as the generated server registers them.
const (
	getRetentionRoute    = http.MethodGet + " " + BaseURL + "/settings/retention"
	updateRetentionRoute = http.MethodPatch + " " + BaseURL + "/settings/retention"
)

// RetentionService reads and changes how long summaries are kept.
type RetentionService interface {
	Get(ctx context.Context) (analytics.Retention, error)
	// Update returns an *analytics.RetentionFixedError or an
	// *analytics.RetentionError when it refuses the change.
	Update(ctx context.Context, p analytics.RetentionPatch) (analytics.Retention, error)
	// FixedFields names the values the environment sets.
	FixedFields() []string
	// Oldest returns from when each level that has rows holds data.
	Oldest(ctx context.Context, r analytics.Retention) (map[store.SummaryLevel]time.Time, error)
}

// RetentionProvider returns the retention service, or nil while the store
// has not opened; the API then answers 503.
type RetentionProvider func() RetentionService

type retentionHandlers struct {
	svc RetentionProvider
	log *slog.Logger
}

func (h retentionHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		getRetentionRoute:    h.get,
		updateRetentionRoute: h.update,
	}
}

func (h retentionHandlers) service(w http.ResponseWriter, r *http.Request) RetentionService {
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("retention settings are not ready"))
	}
	return svc
}

func (h retentionHandlers) get(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	ret, err := svc.Get(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	h.answer(w, r, svc, ret)
}

func (h retentionHandlers) update(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.RetentionSettingsUpdate
	if !decode(w, r, &body) {
		return
	}
	var p analytics.RetentionPatch
	for _, f := range []struct {
		level store.SummaryLevel
		in    *int64
		out   **time.Duration
	}{
		{store.LevelMinute, body.MinuteRetentionMs, &p.Minute},
		{store.LevelHour, body.HourRetentionMs, &p.Hour},
		{store.LevelDay, body.DayRetentionMs, &p.Day},
	} {
		if f.in == nil {
			continue
		}
		d := time.Duration(*f.in) * time.Millisecond
		if b := analytics.RetentionBounds[f.level]; d < b[0] || d > b[1] {
			invalidField(w, r, http.StatusBadRequest, analytics.RetentionFields[f.level], "The value is outside the allowed range.")
			return
		}
		*f.out = &d
	}
	if body.AlertHistoryRetentionMs != nil {
		d := time.Duration(*body.AlertHistoryRetentionMs) * time.Millisecond
		if b := analytics.AlertHistoryBounds; d < b[0] || d > b[1] {
			invalidField(w, r, http.StatusBadRequest, analytics.AlertHistoryField, "The value is outside the allowed range.")
			return
		}
		p.AlertHistory = &d
	}
	if p.Minute == nil && p.Hour == nil && p.Day == nil && p.AlertHistory == nil {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	var fields []string
	for _, f := range []struct {
		level store.SummaryLevel
		set   bool
	}{{store.LevelMinute, p.Minute != nil}, {store.LevelHour, p.Hour != nil}, {store.LevelDay, p.Day != nil}} {
		if f.set {
			fields = append(fields, analytics.RetentionFields[f.level])
		}
	}
	if p.AlertHistory != nil {
		fields = append(fields, analytics.AlertHistoryField)
	}
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.SettingsChanged, TargetID: "retention",
		Details: audit.Details{Fields: fields}})
	ret, err := svc.Update(ctx, p)
	var re *analytics.RetentionError
	var fixed *analytics.RetentionFixedError
	switch {
	case errors.As(err, &fixed):
		writeError(w, r, http.StatusConflict, codeConflict, "This value is set by an environment variable.", map[string]any{"field": fixed.Field})
		return
	case errors.As(err, &re) && re.OutOfRange:
		invalidField(w, r, http.StatusBadRequest, re.Field, "The value is outside the allowed range.")
		return
	case errors.As(err, &re):
		invalidField(w, r, http.StatusUnprocessableEntity, re.Field, "Minute rows can't be kept longer than hour rows, nor hour rows longer than day rows.")
		return
	case err != nil:
		writeUnavailable(w, r, h.log, err)
		return
	}
	h.answer(w, r, svc, ret)
}

func (h retentionHandlers) answer(w http.ResponseWriter, r *http.Request, svc RetentionService, ret analytics.Retention) {
	oldest, err := svc.Oldest(r.Context(), ret)
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	out := gen.RetentionSettings{
		MinuteRetentionMs:       ret.Minute.Milliseconds(),
		HourRetentionMs:         ret.Hour.Milliseconds(),
		DayRetentionMs:          ret.Day.Milliseconds(),
		AlertHistoryRetentionMs: ret.History().Milliseconds(),
		Fixed:                   []gen.RetentionSettingsFixed{},
	}
	for _, f := range svc.FixedFields() {
		out.Fixed = append(out.Fixed, gen.RetentionSettingsFixed(f))
	}
	slices.Sort(out.Fixed)
	at := func(level store.SummaryLevel) nullable.Nullable[gen.Timestamp] {
		if t, ok := oldest[level]; ok {
			return nullable.NewNullableWithValue(apitime.New(t))
		}
		return nullNull[gen.Timestamp]()
	}
	out.Oldest.Minute, out.Oldest.Hour, out.Oldest.Day = at(store.LevelMinute), at(store.LevelHour), at(store.LevelDay)
	writeJSON(w, http.StatusOK, out)
}

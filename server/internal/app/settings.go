package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Keys of the runtime settings in the store's settings table.
const (
	keyMigrationDismissed = "migration.dismissed"
	keyRefreshIntervalMs  = "client.refreshIntervalMs"
	keyMaxLogRows         = "client.maxLogRows"
)

// settingsSlot holds the runtime settings, built once the store has
// opened. Until then GET and PATCH /settings answer 503 and the client
// settings come from the configuration alone.
type settingsSlot struct {
	svc atomic.Pointer[settingsService]
}

func (r *settingsSlot) get() httpapi.SettingsService {
	if s := r.svc.Load(); s != nil {
		return s
	}
	return nil
}

// settingsService keeps an administrator's client settings changes and
// the migration notice's dismissal in the store, so both outlive restarts
// and belong to this install's v4 state, never to v3 data.
type settingsService struct {
	kv        store.Settings
	ui        config.UISettings
	fixed     []string
	migration httpapi.Migration
}

// UseSettings serves the runtime settings from s. legacy and detectedAt
// are the state directory's record of v3 data (T08.1).
func (a *App) UseSettings(s store.Store, legacy bool, detectedAt *time.Time) {
	a.settings.svc.Store(newSettingsService(s.Settings(), a.cfg.UI(), a.cfg.UIFixed(),
		httpapi.Migration{LegacyDetected: legacy, DetectedAt: detectedAt}))
}

// NewSettingsService keeps the runtime settings in kv: ui are the
// configured client settings, fixed the ones the environment sets (see
// config.UIFixed) and m the migration notice as the state directory found
// it; Dismissed is read from kv.
func NewSettingsService(kv store.Settings, ui config.UISettings, fixed []string, m httpapi.Migration) httpapi.SettingsService {
	return newSettingsService(kv, ui, fixed, m)
}

func newSettingsService(kv store.Settings, ui config.UISettings, fixed []string, m httpapi.Migration) *settingsService {
	return &settingsService{kv: kv, ui: ui, fixed: slices.Clone(fixed), migration: m}
}

func (s *settingsService) Fixed() []string { return slices.Clone(s.fixed) }

func (s *settingsService) UI(ctx context.Context) (config.UISettings, error) {
	ui := s.ui
	for _, f := range []struct {
		key, field string
		dst        *int64
	}{
		{keyRefreshIntervalMs, "refreshIntervalMs", &ui.RefreshIntervalMs},
		{keyMaxLogRows, "maxLogRows", &ui.MaxLogsDisplay},
	} {
		if slices.Contains(s.fixed, f.field) {
			continue
		}
		var v int64
		switch ok, err := s.read(ctx, f.key, &v); {
		case err != nil:
			return config.UISettings{}, err
		case ok:
			*f.dst = v
		}
	}
	return ui, nil
}

func (s *settingsService) Migration(ctx context.Context) (httpapi.Migration, error) {
	m := s.migration
	if _, err := s.read(ctx, keyMigrationDismissed, &m.Dismissed); err != nil {
		return httpapi.Migration{}, err
	}
	return m, nil
}

func (s *settingsService) DismissMigration(ctx context.Context) error {
	return s.kv.Set(ctx, keyMigrationDismissed, []byte("true"))
}

func (s *settingsService) UpdateClient(ctx context.Context, c httpapi.ClientChange) error {
	type change struct {
		key, field string
		v          *int64
	}
	changes := []change{{keyMaxLogRows, "maxLogRows", c.MaxLogRows}, {keyRefreshIntervalMs, "refreshIntervalMs", c.RefreshIntervalMs}}
	for _, ch := range changes {
		if ch.v != nil && slices.Contains(s.fixed, ch.field) {
			return &httpapi.SettingFixedError{Field: ch.field}
		}
	}
	for _, ch := range changes {
		if ch.v == nil {
			continue
		}
		b, err := json.Marshal(*ch.v)
		if err != nil {
			return err
		}
		if err := s.kv.Set(ctx, ch.key, b); err != nil {
			return err
		}
	}
	return nil
}

// read decodes the value stored under key into v; false when unset.
func (s *settingsService) read(ctx context.Context, key string, v any) (bool, error) {
	b, err := s.kv.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("setting %s: %w", key, err)
	}
	return true, nil
}

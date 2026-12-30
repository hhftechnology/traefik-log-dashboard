package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// APIVersion is the contract's info.version (api/openapi.yaml); a test
// keeps the two equal. It is kept in buildinfo, which reports it with the
// build's version.
const APIVersion = buildinfo.APIVersion

// ClientSettings maps the configured web app settings to the contract's
// ClientSettings. Where v3 accepted a wider range than the contract, the
// value is held to the contract's bounds so the response always validates.
//
// BasePath keeps the configuration's form: "" for the root, "/logs" for a
// subpath. The pre-v4 web app joins it with paths that start with "/", so
// "/" would give it "//api/...".
//
// features.geography follows the configuration (UISettings.Geography):
// GeoIP on with a local database file. features.countryOutlines follows
// DASHBOARD_COUNTRY_OUTLINES. map is the configured basemap. Host monitoring and alerts report
// false until their packets land.
func ClientSettings(ui config.UISettings) gen.ClientSettings {
	var s gen.ClientSettings
	s.ApiVersion = APIVersion
	s.BasePath = ui.BasePath
	s.ShowDemoPage = ui.ShowDemoPage
	s.SkipIntroPage = ui.SkipIntroPage
	s.RefreshIntervalMs = int(min(max(ui.RefreshIntervalMs, 1000), 3_600_000))
	s.MaxLogRows = int(min(max(ui.MaxLogsDisplay, 100), 100_000))
	s.MaxHistoryRows = int(min(max(ui.MaxHistoryLoad, 100), 1_000_000))
	s.TopItems = int(min(max(ui.TrafficTopItemsLimit, 1), 100))
	s.ParserTrendWindowMs = ui.ParserTrendWindowMinutes * 60_000
	s.AgentsManagedByEnvironment = ui.AgentsEnvOnly
	s.Features.Geography = ui.Geography
	s.Features.CountryOutlines = ui.CountryOutlines
	s.Map = gen.MapSettings{
		Enabled:       ui.Map.Enabled,
		LightStyleUrl: ui.Map.LightStyleURL,
		DarkStyleUrl:  ui.Map.DarkStyleURL,
		Attribution:   ui.Map.Attribution,
	}
	s.InternalTraffic.HiddenByDefault = ui.HideInternalTrafficDefault
	s.InternalTraffic.PathPrefixes = slices.Clone(ui.InternalNoisePathPrefixes)
	s.InternalTraffic.ServicePatterns = slices.Clone(ui.InternalNoiseServicePatterns)
	s.Appearance.Density = gen.Comfortable
	s.Appearance.ChartPalette = nullable.NewNullNullable[string]()
	s.Appearance.ThemeTokens = map[string]string{}
	return s
}

// HeldToContract names the settings whose configured value ClientSettings
// moved into the contract's range, so the server can log them at start.
func HeldToContract(ui config.UISettings) []string {
	s := ClientSettings(ui)
	var out []string
	for _, c := range []struct {
		name       string
		set, given int64
	}{
		{"DASHBOARD_REFRESH_INTERVAL_MS", ui.RefreshIntervalMs, int64(s.RefreshIntervalMs)},
		{"DASHBOARD_MAX_LOGS_DISPLAY", ui.MaxLogsDisplay, int64(s.MaxLogRows)},
		{"DASHBOARD_MAX_HISTORY_LOAD", ui.MaxHistoryLoad, int64(s.MaxHistoryRows)},
		{"DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT", ui.TrafficTopItemsLimit, int64(s.TopItems)},
	} {
		if c.set != c.given {
			out = append(out, fmt.Sprintf("%s is %d; the web client gets %d, the nearest value the API contract allows", c.name, c.set, c.given))
		}
	}
	return out
}

// RuntimeConfig is what runtime-config.js puts in
// window.__DASHBOARD_CONFIG__: the contract's ClientSettings, plus the v3
// names the pre-v4 web app still reads, until T17.8 moves the app to the
// contract's names and drops them. No name is in both sets with a
// different meaning.
func RuntimeConfig(ui config.UISettings) (map[string]any, error) {
	b, err := json.Marshal(ClientSettings(ui))
	if err != nil {
		return nil, fmt.Errorf("encode client settings: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("decode client settings: %w", err)
	}
	for k, v := range map[string]any{
		"baseDomain":                   ui.BaseDomain,
		"maxLogsDisplay":               ui.MaxLogsDisplay,
		"maxHistoryLoad":               ui.MaxHistoryLoad,
		"trafficTopItemsLimit":         ui.TrafficTopItemsLimit,
		"parserTrendWindowMinutes":     ui.ParserTrendWindowMinutes,
		"agentsEnvOnly":                ui.AgentsEnvOnly,
		"hideInternalTrafficDefault":   ui.HideInternalTrafficDefault,
		"internalNoisePathPrefixes":    slices.Clone(ui.InternalNoisePathPrefixes),
		"internalNoiseServicePatterns": slices.Clone(ui.InternalNoiseServicePatterns),
	} {
		out[k] = v
	}
	return out, nil
}

// GetClientSettings answers GET /api/v1/settings/client.
func (s *apiServer) GetClientSettings(ctx context.Context, _ gen.GetClientSettingsRequestObject) (gen.GetClientSettingsResponseObject, error) {
	return gen.GetClientSettings200JSONResponse{
		Body:    ClientSettings(s.ui),
		Headers: gen.GetClientSettings200ResponseHeaders{XRequestId: RequestIDFrom(ctx)},
	}, nil
}

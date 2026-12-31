package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
)

// Release and version routes as the generated server registers them.
const (
	releaseStatusRoute  = http.MethodGet + " " + BaseURL + "/releases/status"
	releaseRefreshRoute = http.MethodPost + " " + BaseURL + "/releases/refresh"
	versionsRoute       = http.MethodGet + " " + BaseURL + "/versions"
)

// codeUpdateChecksOff answers a refresh while update checks are turned off.
const codeUpdateChecksOff = "update_checks_off"

// ReleasesSource is the update checker (package releases).
type ReleasesSource interface {
	// Status returns what the checker knows, with every agent.
	Status(ctx context.Context) releases.Status
	// Refresh checks now; it answers releases.ErrDisabled or a
	// *releases.CooldownError when it may not.
	Refresh(ctx context.Context) (releases.Status, error)
}

// releaseHandlers serves the update check status, the refresh and the
// versions report. authorize has already checked the permission; each
// answer lists only the agents the caller may see. The embedded interface
// is nil: only the methods below are routed to it.
type releaseHandlers struct {
	gen.ServerInterface
	src      ReleasesSource
	versions releases.AgentSource
	log      *slog.Logger
}

func (h releaseHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	routes := map[string]http.HandlerFunc{}
	if h.src != nil {
		routes[releaseStatusRoute] = wrapper.GetReleaseStatus
		routes[releaseRefreshRoute] = wrapper.RefreshReleaseStatus
	}
	if h.versions != nil {
		routes[versionsRoute] = wrapper.GetVersions
	}
	return routes
}

func (h releaseHandlers) GetReleaseStatus(w http.ResponseWriter, r *http.Request, _ gen.GetReleaseStatusParams) {
	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have permission for this.", nil)
		return
	}
	writeJSON(w, http.StatusOK, releaseStatusBody(h.src.Status(r.Context()), sub))
}

func (h releaseHandlers) RefreshReleaseStatus(w http.ResponseWriter, r *http.Request, _ gen.RefreshReleaseStatusParams) {
	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have permission for this.", nil)
		return
	}
	st, err := h.src.Refresh(r.Context())
	var cooldown *releases.CooldownError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, releaseStatusBody(st, sub))
	case errors.Is(err, releases.ErrDisabled):
		writeError(w, r, http.StatusConflict, codeUpdateChecksOff, "Update checks are turned off on this server.", nil)
	case errors.As(err, &cooldown):
		wait := max(1, int(math.Ceil(time.Until(cooldown.RetryAt).Seconds())))
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		writeError(w, r, http.StatusTooManyRequests, codeRateLimited, "Updates were checked moments ago; try again later.",
			map[string]any{"retryAt": apitime.New(cooldown.RetryAt).String()})
	default:
		h.log.ErrorContext(r.Context(), "update check failed", "request_id", RequestIDFrom(r.Context()), "error", err)
		writeInternalError(w, r)
	}
}

func (h releaseHandlers) GetVersions(w http.ResponseWriter, r *http.Request, _ gen.GetVersionsParams) {
	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have permission for this.", nil)
		return
	}
	list, err := h.versions(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	info := buildinfo.Get()
	body := gen.Versions{
		Dashboard: gen.DashboardBuild{
			Version:    info.Version,
			ApiVersion: APIVersion,
			Commit:     nullable.NewNullNullable[string](),
			// Builds record no build time (T23.1).
			BuiltAt: nullable.NewNullNullable[gen.Timestamp](),
		},
		// No build records the Traefik versions it was tested with yet;
		// the latest release's tested Traefik is in the release status.
		TraefikTested: []string{},
		Agents:        []gen.AgentVersionReport{},
	}
	if info.Revision != "" {
		body.Dashboard.Commit = nullable.NewNullableWithValue(info.Revision)
	}
	for _, a := range list {
		if !sub.SeesAgent(a.ID) {
			continue
		}
		body.Agents = append(body.Agents, gen.AgentVersionReport{
			AgentId:    a.ID,
			Name:       a.Name,
			Version:    nullString(a.Version),
			ApiVersion: nullString(a.APIVersion),
		})
	}
	writeJSON(w, http.StatusOK, body)
}

// releaseStatusBody is the contract's ReleaseStatus, with only the agents
// sub may see.
func releaseStatusBody(st releases.Status, sub policy.Subject) gen.ReleaseStatus {
	body := gen.ReleaseStatus{
		Disabled: st.Disabled,
		Checking: st.Checking,
		Installed: gen.InstalledReleases{
			Dashboard: st.Installed.Dashboard,
			Agents:    []gen.InstalledAgentRelease{},
		},
		Latest:           nullable.NewNullNullable[gen.LatestRelease](),
		UpstreamTraefik:  nullString(st.UpstreamTraefik),
		BelowMinimumSafe: gen.ReleaseSafety{Dashboard: nullBool(st.BelowMinimumSafe.Dashboard)},
		UpdateAvailable:  nullBool(st.UpdateAvailable),
		LastAttempt:      zeroNull(st.LastAttempt),
		LastSuccess:      zeroNull(st.LastSuccess),
		Failure:          nullable.NewNullNullable[gen.ReleaseCheckFailure](),
		RetryAt:          zeroNull(st.RetryAt),
		Stale:            st.Stale,
	}
	if body.Installed.Dashboard == "" {
		body.Installed.Dashboard = "dev"
	}
	for _, a := range st.Installed.Agents {
		if !sub.SeesAgent(a.ID) {
			continue
		}
		body.Installed.Agents = append(body.Installed.Agents, gen.InstalledAgentRelease{
			AgentId:          a.ID,
			Name:             a.Name,
			Version:          nullString(a.Version),
			ApiVersion:       nullString(a.APIVersion),
			UpdateAvailable:  nullBool(a.UpdateAvailable),
			BelowMinimumSafe: nullBool(a.BelowMinimumSafe),
		})
	}
	if l := st.Latest; l != nil {
		body.Latest = nullable.NewNullableWithValue(gen.LatestRelease{
			Version:     l.Version,
			ApiVersion:  l.APIVersion,
			PublishedAt: zeroNull(l.PublishedAt),
			Url:         l.URL,
			MinimumSafe: gen.ReleaseMinimumSafe{
				Dashboard: l.MinimumSafe.Dashboard, Agent: l.MinimumSafe.Agent, Cli: l.MinimumSafe.CLI,
			},
			TraefikTested: l.TraefikTested,
			Images: gen.ReleaseImages{
				Dashboard: gen.ReleaseImage{Digest: l.Dashboard.Digest, Repositories: l.Dashboard.Repositories},
				Agent:     gen.ReleaseImage{Digest: l.Agent.Digest, Repositories: l.Agent.Repositories},
			},
			Compatibility: l.Compatibility,
		})
	}
	if st.Failure != "" {
		body.Failure = nullable.NewNullableWithValue(gen.ReleaseCheckFailure(st.Failure))
	}
	return body
}

func nullBool(b *bool) nullable.Nullable[bool] {
	if b == nil {
		return nullable.NewNullNullable[bool]()
	}
	return nullable.NewNullableWithValue(*b)
}

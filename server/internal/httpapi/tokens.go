package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/token"
)

// codeTokenConflict answers a request with two different API tokens.
const codeTokenConflict = "token_conflict"

// Token and device session routes as the generated server registers them.
const (
	listTokensRoute          = http.MethodGet + " " + BaseURL + "/me/tokens"
	createTokenRoute         = http.MethodPost + " " + BaseURL + "/me/tokens"
	revokeTokenRoute         = http.MethodDelete + " " + BaseURL + "/me/tokens/{tokenId}"
	revokeOtherSessionsRoute = http.MethodDelete + " " + BaseURL + "/sessions"
	listUserSessionsRoute    = http.MethodGet + " " + BaseURL + "/users/{userId}/sessions"
	revokeUserSessionRoute   = http.MethodDelete + " " + BaseURL + "/users/{userId}/sessions/{sessionId}"
)

// routePermissions is the x-permission of every protected operation in
// api/openapi.yaml; TestRoutePermissionsMatchContract keeps the two in
// step. An API token request may use a route only when the token's
// effective scopes hold its permission. The role and permission work
// (T09.6) checks signed-in users against the same names.
var routePermissions = map[string]string{
	http.MethodGet + " " + BaseURL + "/agents":                                           "agents:read",
	http.MethodPost + " " + BaseURL + "/agents":                                          "agents:write",
	http.MethodPost + " " + BaseURL + "/agents/bulk":                                     "agents:write",
	http.MethodGet + " " + BaseURL + "/agents/export":                                    "agents:write",
	http.MethodPost + " " + BaseURL + "/agents/import":                                   "agents:write",
	http.MethodDelete + " " + BaseURL + "/agents/{agentId}":                              "agents:write",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}":                                 "agents:read",
	http.MethodPatch + " " + BaseURL + "/agents/{agentId}":                               "agents:write",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/health":                          "agents:read",
	http.MethodPost + " " + BaseURL + "/agents/{agentId}/health/check":                   "agents:read",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/log-files":                       "log-files:read",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/log-files/{fileName}":            "log-files:read",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/access":                     "logs:read",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/access/export":              "logs:export",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/access/{recordId}":          "logs:read-sensitive",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/error":                      "logs:read",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/stream":                     "logs:read",
	http.MethodGet + " " + BaseURL + "/agents/{agentId}/system":                          "metrics:read",
	http.MethodGet + " " + BaseURL + "/alerts/history":                                   "alerts:read",
	http.MethodGet + " " + BaseURL + "/alerts/history/stats":                             "alerts:read",
	http.MethodGet + " " + BaseURL + "/alerts/rules":                                     "alerts:read",
	http.MethodPost + " " + BaseURL + "/alerts/rules":                                    "alerts:write",
	http.MethodDelete + " " + BaseURL + "/alerts/rules/{ruleId}":                         "alerts:write",
	http.MethodGet + " " + BaseURL + "/alerts/rules/{ruleId}":                            "alerts:read",
	http.MethodPatch + " " + BaseURL + "/alerts/rules/{ruleId}":                          "alerts:write",
	http.MethodPost + " " + BaseURL + "/alerts/rules/{ruleId}/test":                      "alerts:write",
	http.MethodPost + " " + BaseURL + "/alerts/runs":                                     "alerts:write",
	http.MethodGet + " " + BaseURL + "/alerts/runs/{runId}":                              "alerts:read",
	http.MethodGet + " " + BaseURL + "/geography/countries":                              "geography:read",
	http.MethodPost + " " + BaseURL + "/geography/lookup":                                "geography:read",
	http.MethodGet + " " + BaseURL + "/geography/status":                                 "geography:read",
	http.MethodGet + " " + BaseURL + "/me/agent-selection":                               "account:read",
	http.MethodPut + " " + BaseURL + "/me/agent-selection":                               "account:write",
	http.MethodPost + " " + BaseURL + "/me/password":                                     "account:write",
	http.MethodGet + " " + BaseURL + "/me/tokens":                                        "account:read",
	http.MethodPost + " " + BaseURL + "/me/tokens":                                       "account:write",
	http.MethodDelete + " " + BaseURL + "/me/tokens/{tokenId}":                           "account:write",
	http.MethodGet + " " + BaseURL + "/metrics/clients":                                  "metrics:read",
	http.MethodGet + " " + BaseURL + "/metrics/system":                                   "metrics:read",
	http.MethodGet + " " + BaseURL + "/metrics/traffic":                                  "metrics:read",
	http.MethodGet + " " + BaseURL + "/notifications/deliveries":                         "notifications:read",
	http.MethodGet + " " + BaseURL + "/notifications/destinations":                       "notifications:read",
	http.MethodPost + " " + BaseURL + "/notifications/destinations":                      "notifications:write",
	http.MethodPost + " " + BaseURL + "/notifications/destinations/test":                 "notifications:write",
	http.MethodDelete + " " + BaseURL + "/notifications/destinations/{destinationId}":    "notifications:write",
	http.MethodGet + " " + BaseURL + "/notifications/destinations/{destinationId}":       "notifications:read",
	http.MethodPatch + " " + BaseURL + "/notifications/destinations/{destinationId}":     "notifications:write",
	http.MethodPost + " " + BaseURL + "/notifications/destinations/{destinationId}/test": "notifications:write",
	http.MethodGet + " " + BaseURL + "/overview":                                         "metrics:read",
	http.MethodGet + " " + BaseURL + "/roles":                                            "users:read",
	http.MethodDelete + " " + BaseURL + "/sessions":                                      "account:write",
	http.MethodGet + " " + BaseURL + "/sessions":                                         "account:read",
	http.MethodDelete + " " + BaseURL + "/sessions/current":                              "account:write",
	http.MethodGet + " " + BaseURL + "/sessions/current":                                 "account:read",
	http.MethodDelete + " " + BaseURL + "/sessions/{sessionId}":                          "account:write",
	http.MethodGet + " " + BaseURL + "/settings":                                         "settings:read",
	http.MethodPatch + " " + BaseURL + "/settings":                                       "settings:write",
	http.MethodGet + " " + BaseURL + "/users":                                            "users:read",
	http.MethodPost + " " + BaseURL + "/users":                                           "users:write",
	http.MethodDelete + " " + BaseURL + "/users/{userId}":                                "users:write",
	http.MethodGet + " " + BaseURL + "/users/{userId}":                                   "users:read",
	http.MethodPatch + " " + BaseURL + "/users/{userId}":                                 "users:write",
	http.MethodGet + " " + BaseURL + "/users/{userId}/sessions":                          "users:read",
	http.MethodDelete + " " + BaseURL + "/users/{userId}/sessions/{sessionId}":           "users:write",
	http.MethodGet + " " + BaseURL + "/versions":                                         "system:read",
}

// tokenScopeAllows reports whether a token's effective scopes hold the
// route's permission. A session caller is not checked here.
func tokenScopeAllows(p auth.Principal, pattern string) bool {
	if p.TokenID == "" {
		return true
	}
	perm, ok := routePermissions[pattern]
	if !ok {
		return false
	}
	for _, sc := range p.Scopes {
		if sc == perm {
			return true
		}
	}
	return false
}

func tokenJSON(t store.APIToken) gen.ApiToken {
	out := gen.ApiToken{
		Id: t.ID, Name: t.Name, Scopes: make([]gen.Permission, len(t.Scopes)),
		CreatedAt: apitime.New(t.CreatedAt), ExpiresAt: apitime.New(t.ExpiresAt),
		AgentIds: nullable.NewNullNullable[[]gen.Id](), LastUsedAt: nullable.NewNullNullable[gen.Timestamp](),
	}
	copy(out.Scopes, t.Scopes)
	if t.AgentIDs != nil {
		out.AgentIds = nullable.NewNullableWithValue(append([]gen.Id{}, t.AgentIDs...))
	}
	if t.LastUsedAt != nil {
		out.LastUsedAt = nullable.NewNullableWithValue(apitime.New(*t.LastUsedAt))
	}
	return out
}

func (h accountHandlers) listTokens(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	list, err := svc.Tokens.List(r.Context(), p.ID)
	if err != nil {
		h.storeFailure(w, r, "list tokens", err)
		return
	}
	out := gen.ApiTokenList{Items: make([]gen.ApiToken, 0, len(list))}
	for _, t := range list {
		out.Items = append(out.Items, tokenJSON(t))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h accountHandlers) createToken(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	var body gen.ApiTokenCreate
	if !decode(w, r, &body) {
		return
	}
	req := token.Request{Name: body.Name, Scopes: body.Scopes}
	if body.AgentIds.IsSpecified() && !body.AgentIds.IsNull() {
		req.AgentIDs = append([]string{}, body.AgentIds.MustGet()...)
	}
	if body.ExpiresInDays != nil {
		days := *body.ExpiresInDays
		if days < 1 || days > 365 {
			invalidField(w, r, http.StatusBadRequest, "expiresInDays", "The body is not valid.")
			return
		}
		req.Lifetime = time.Duration(days) * 24 * time.Hour
	}
	owner, err := svc.Accounts.Get(r.Context(), p.ID)
	if err != nil {
		h.storeFailure(w, r, "read user", err)
		return
	}
	text, t, err := svc.Tokens.Create(r.Context(), owner, req)
	var in *token.InputError
	switch {
	case errors.As(err, &in):
		invalidField(w, r, http.StatusUnprocessableEntity, in.Field, "The token request is not valid: "+in.Message+".")
		return
	case err != nil:
		h.storeFailure(w, r, "create token", err)
		return
	}
	base := tokenJSON(t)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, gen.ApiTokenCreated{
		Id: base.Id, Name: base.Name, Scopes: base.Scopes, AgentIds: base.AgentIds,
		CreatedAt: base.CreatedAt, ExpiresAt: base.ExpiresAt, LastUsedAt: base.LastUsedAt, Token: text,
	})
}

func (h accountHandlers) revokeToken(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	err := svc.Tokens.Revoke(r.Context(), p.ID, r.PathValue("tokenId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such token of yours.", nil)
	case err != nil:
		h.storeFailure(w, r, "revoke token", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h accountHandlers) revokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	if _, err := svc.Sessions.RevokeOthers(r.Context(), p.ID, p.SessionID); err != nil {
		h.storeFailure(w, r, "revoke sessions", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h accountHandlers) listUserSessions(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	userID := r.PathValue("userId")
	if _, err := svc.Accounts.Get(r.Context(), userID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, codeNotFound, "No such user.", nil)
			return
		}
		h.storeFailure(w, r, "read user", err)
		return
	}
	list, err := svc.Sessions.List(r.Context(), userID)
	if err != nil {
		h.storeFailure(w, r, "list sessions", err)
		return
	}
	out := gen.SessionList{Items: make([]gen.Session, 0, len(list))}
	for _, s := range list {
		out.Items = append(out.Items, sessionJSON(s, ""))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h accountHandlers) revokeUserSession(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	err := svc.Sessions.Revoke(r.Context(), r.PathValue("userId"), r.PathValue("sessionId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such session of that user.", nil)
	case err != nil:
		h.storeFailure(w, r, "revoke session", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// hasSessionCookie reports whether a request carries a session cookie.
func hasSessionCookie(r *http.Request) bool {
	for _, name := range []string{session.HostCookieName, session.CookieName} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return true
		}
	}
	return false
}

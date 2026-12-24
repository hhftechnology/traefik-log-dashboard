package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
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
		CreatedAt: base.CreatedAt, ExpiresAt: base.ExpiresAt, LastUsedAt: base.LastUsedAt, Token: &text,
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
		h.changed(p.ID) // streams open with the token end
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
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.SessionRevoked, Details: audit.Details{UserID: p.ID, Scope: "others"}})
	if _, err := svc.Sessions.RevokeOthers(ctx, p.ID, p.SessionID); err != nil {
		h.storeFailure(w, r, "revoke sessions", err)
		return
	}
	h.changed(p.ID)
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
	userID := r.PathValue("userId")
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.SessionRevoked, TargetID: r.PathValue("sessionId"),
		Details: audit.Details{UserID: userID, Scope: "one"}})
	err := svc.Sessions.Revoke(ctx, userID, r.PathValue("sessionId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such session of that user.", nil)
	case err != nil:
		h.storeFailure(w, r, "revoke session", err)
	default:
		h.changed(userID)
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

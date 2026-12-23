package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/token"
)

// Error codes of accounts and sessions.
const (
	codeForbidden     = "forbidden"
	codeConflict      = "conflict"
	codeCursorInvalid = "cursor_invalid"
)

// Account routes as the generated server registers them.
const (
	signInRoute         = http.MethodPost + " " + BaseURL + "/sessions"
	listSessionsRoute   = http.MethodGet + " " + BaseURL + "/sessions"
	currentSessionRoute = http.MethodGet + " " + BaseURL + "/sessions/current"
	signOutRoute        = http.MethodDelete + " " + BaseURL + "/sessions/current"
	revokeSessionRoute  = http.MethodDelete + " " + BaseURL + "/sessions/{sessionId}"
	changePasswordRoute = http.MethodPost + " " + BaseURL + "/me/password"
	listUsersRoute      = http.MethodGet + " " + BaseURL + "/users"
	createUserRoute     = http.MethodPost + " " + BaseURL + "/users"
	getUserRoute        = http.MethodGet + " " + BaseURL + "/users/{userId}"
	updateUserRoute     = http.MethodPatch + " " + BaseURL + "/users/{userId}"
	deleteUserRoute     = http.MethodDelete + " " + BaseURL + "/users/{userId}"
)

// signedOut reports whether an operation is served without a session once
// setup is complete: the ones open before setup, and sign-in itself.
func signedOut(pattern string) bool {
	return openBeforeSetup[pattern] || pattern == signInRoute
}

// AccountsProvider returns the account service, or nil while it is not
// ready (the store has not opened); the API then answers 503.
type AccountsProvider func() *identity.Service

// requireAuth admits a request only with a credential the authenticator
// accepts. It puts the caller in the context, where handlers read it with
// auth.FromContext, and marks the answer as not to be cached.
// An API token may use only routes its effective scopes allow.
func requireAuth(authn auth.Authenticator, log *slog.Logger, pattern string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p, err := authn.Authenticate(r)
		switch {
		case errors.Is(err, auth.ErrCredentialConflict):
			writeError(w, r, http.StatusUnauthorized, codeTokenConflict,
				"The request carries two different API tokens.", nil)
			return
		case errors.Is(err, auth.ErrUnauthenticated):
			writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
			return
		case err != nil:
			writeUnavailable(w, r, log, err)
			return
		}
		if !tokenScopeAllows(p, pattern) {
			writeError(w, r, http.StatusForbidden, codeForbidden, "This API token's scopes do not allow this operation.", nil)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.NewContext(r.Context(), p)))
	})
}

// crossOrigin refuses state-changing requests a browser sent from another
// origin, so another site can't act with the session cookie. Requests
// from tools that send no browser headers pass, and so do API token
// requests without a session cookie: a token is never sent by a browser
// on its own, so another site cannot ride on it.
func crossOrigin(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusForbidden, codeForbidden, "Cross-origin requests that change state are refused.", nil)
	}))
	checked := cop.Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token.Present(r) && !hasSessionCookie(r) {
			next.ServeHTTP(w, r)
			return
		}
		checked.ServeHTTP(w, r)
	})
}

// accountHandlers serves sign-in, sessions, the caller's password and
// user administration.
type accountHandlers struct {
	svc AccountsProvider
	log *slog.Logger
}

func (h accountHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		signInRoute:         h.signIn,
		listSessionsRoute:   h.listSessions,
		currentSessionRoute: h.currentSession,
		signOutRoute:        h.signOut,
		revokeSessionRoute:  h.revokeSession,
		changePasswordRoute: h.changePassword,
		listUsersRoute:      admin(h.listUsers),
		createUserRoute:     admin(h.createUser),
		getUserRoute:        admin(h.getUser),
		updateUserRoute:     admin(h.updateUser),
		deleteUserRoute:     admin(h.deleteUser),

		listTokensRoute:          h.listTokens,
		createTokenRoute:         h.createToken,
		revokeTokenRoute:         h.revokeToken,
		revokeOtherSessionsRoute: h.revokeOtherSessions,
		listUserSessionsRoute:    admin(h.listUserSessions),
		revokeUserSessionRoute:   admin(h.revokeUserSession),
	}
}

// service returns the account service or answers 503.
func (h accountHandlers) service(w http.ResponseWriter, r *http.Request) *identity.Service {
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("account service is not ready"))
	}
	return svc
}

// sessionCaller returns the signed-in user requireAuth admitted. Session
// operations need a session, not just any credential.
func sessionCaller(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.FromContext(r.Context())
	if ok && p.TokenID != "" {
		writeError(w, r, http.StatusForbidden, codeForbidden,
			"This operation needs a signed-in session, not an API token.", nil)
		return auth.Principal{}, false
	}
	if !ok || p.SessionID == "" {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return auth.Principal{}, false
	}
	return p, true
}

// admin guards user administration with the administrator role. The role
// and permission work (T09.6) replaces this check with users:read and
// users:write.
func admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.FromContext(r.Context())
		if !ok {
			writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
			return
		}
		if p.Role != store.RoleAdmin {
			writeError(w, r, http.StatusForbidden, codeForbidden, "Only administrators manage users.", nil)
			return
		}
		next(w, r)
	}
}

// decode reads a JSON body into v, refusing unknown fields.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeRequestError(w, r, err)
		return false
	}
	return true
}

func invalidField(w http.ResponseWriter, r *http.Request, status int, field, message string) {
	writeError(w, r, status, codeValidationFailed, message, map[string]any{"field": field})
}

func writeRateLimited(w http.ResponseWriter, r *http.Request, e *identity.RateLimitError) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(e.RetryAfter.Seconds()))))
	writeError(w, r, http.StatusTooManyRequests, codeRateLimited, "Too many attempts; try again later.", nil)
}

// storeFailure answers an error the handler has no other answer for.
func (h accountHandlers) storeFailure(w http.ResponseWriter, r *http.Request, what string, err error) {
	if errors.Is(err, store.ErrUnavailable) {
		writeUnavailable(w, r, h.log, err)
		return
	}
	h.log.ErrorContext(r.Context(), what+" failed", "request_id", RequestIDFrom(r.Context()), "error", err)
	writeInternalError(w, r)
}

func (h accountHandlers) signIn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.SignInRequest
	if !decode(w, r, &body) {
		return
	}
	switch length := utf8.RuneCountInString; {
	case body.Username == "" || length(body.Username) > identity.MaxUsernameLen:
		invalidField(w, r, http.StatusBadRequest, "username", "The body is not valid.")
		return
	case body.Password == nil || *body.Password == "" || length(*body.Password) > identity.MaxPasswordBytes:
		invalidField(w, r, http.StatusBadRequest, "password", "The body is not valid.")
		return
	}
	prev, hadPrev := svc.Sessions.Previous(r)
	in, err := svc.Login.SignIn(r.Context(), identity.SignInAttempt{
		Client: clientPrefix(r), Username: body.Username, Password: *body.Password, UserAgent: r.UserAgent(),
	})
	var limited *identity.RateLimitError
	switch {
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
		return
	case errors.Is(err, identity.ErrSignInFailed):
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "The username or password is wrong.", nil)
		return
	case err != nil:
		h.storeFailure(w, r, "sign-in", err)
		return
	}
	// A new sign-in replaces the session this browser had, so a session
	// planted before sign-in never becomes the one that holds privileges.
	if hadPrev {
		_ = svc.Sessions.Revoke(r.Context(), prev.UserID, prev.ID)
	}
	svc.Sessions.SetCookie(w, r, in.Secret, in.Session)
	out := sessionJSON(in.Session, in.Session.ID)
	out.User = sessionUserJSON(in.User)
	writeJSON(w, http.StatusCreated, out)
}

func (h accountHandlers) currentSession(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	list, err := svc.Sessions.List(r.Context(), p.ID)
	if err != nil {
		h.storeFailure(w, r, "read session", err)
		return
	}
	i := slices.IndexFunc(list, func(s store.Session) bool { return s.ID == p.SessionID })
	u, err := svc.Accounts.Get(r.Context(), p.ID)
	if i < 0 || errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return
	}
	if err != nil {
		h.storeFailure(w, r, "read user", err)
		return
	}
	out := sessionJSON(list[i], p.SessionID)
	out.User = sessionUserJSON(u)
	writeJSON(w, http.StatusOK, out)
}

func (h accountHandlers) signOut(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	err := svc.Sessions.Revoke(r.Context(), p.ID, p.SessionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.storeFailure(w, r, "sign-out", err)
		return
	}
	svc.Sessions.ClearCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (h accountHandlers) listSessions(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	list, err := svc.Sessions.List(r.Context(), p.ID)
	if err != nil {
		h.storeFailure(w, r, "list sessions", err)
		return
	}
	out := gen.SessionList{Items: make([]gen.Session, 0, len(list))}
	for _, s := range list {
		out.Items = append(out.Items, sessionJSON(s, p.SessionID))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h accountHandlers) revokeSession(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	err := svc.Sessions.Revoke(r.Context(), p.ID, r.PathValue("sessionId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such session of yours.", nil)
	case err != nil:
		h.storeFailure(w, r, "revoke session", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h accountHandlers) changePassword(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	var body gen.PasswordChange
	if !decode(w, r, &body) {
		return
	}
	if body.CurrentPassword == nil || *body.CurrentPassword == "" {
		invalidField(w, r, http.StatusBadRequest, "currentPassword", "The body is not valid.")
		return
	}
	if body.NewPassword == nil {
		invalidField(w, r, http.StatusBadRequest, "newPassword", "The body is not valid.")
		return
	}
	err := svc.Login.ChangePassword(r.Context(), p.ID, p.SessionID, clientPrefix(r), *body.CurrentPassword, *body.NewPassword)
	var limited *identity.RateLimitError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
	case errors.Is(err, identity.ErrWrongPassword):
		invalidField(w, r, http.StatusUnprocessableEntity, "currentPassword", "The current password is wrong.")
	case errors.Is(err, identity.ErrInvalidInput):
		invalidField(w, r, http.StatusUnprocessableEntity, "newPassword", passwordRule)
	default:
		h.storeFailure(w, r, "change password", err)
	}
}

// passwordRule is the policy in words, for a refused new password.
const passwordRule = "The password must be at least 15 characters and at most 1024 bytes."

const (
	defaultPageSize = 100
	maxPageSize     = 1000
	cursorPrefix    = "u1."
)

// usersCursor is the position after a username. It only marks a place in
// a list the caller may read in full, so it is encoded, not signed.
func usersCursor(username string) string {
	return cursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(username))
}

func parseUsersCursor(c string) (string, bool) {
	rest, ok := strings.CutPrefix(c, cursorPrefix)
	if !ok {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}

func (h accountHandlers) listUsers(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	limit := defaultPageSize
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			invalidField(w, r, http.StatusBadRequest, "limit", "limit must be 1 to 1000.")
			return
		}
		limit = n
	}
	after := ""
	if c := q.Get("cursor"); c != "" {
		var ok bool
		if after, ok = parseUsersCursor(c); !ok {
			writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this list issued.", nil)
			return
		}
	}
	list, err := svc.Accounts.List(r.Context(), after, limit+1)
	if err != nil {
		h.storeFailure(w, r, "list users", err)
		return
	}
	page := gen.UserPage{NextCursor: nullable.NewNullNullable[gen.NextCursor]()}
	if len(list) > limit {
		list = list[:limit]
		page.NextCursor = nullable.NewNullableWithValue(usersCursor(list[len(list)-1].Username))
	}
	page.Items = make([]gen.User, 0, len(list))
	for _, u := range list {
		page.Items = append(page.Items, userJSON(u))
	}
	writeJSON(w, http.StatusOK, page)
}

// unsupportedAccess names a field that sets agent access or grants, which
// the role and permission work (T09.6) adds. Until then access follows the
// role only, and a request that asks for more is refused, never silently
// cut down.
func unsupportedAccess(access *gen.AgentAccess, grants *[]gen.Permission) string {
	switch {
	case access != nil && (access.All || len(access.AgentIds) > 0):
		return "agentAccess"
	case grants != nil && len(*grants) > 0:
		return "grants"
	}
	return ""
}

const accessMessage = "Agent access and grants can't be set yet; access follows the role."

func (h accountHandlers) createUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.UserCreate
	if !decode(w, r, &body) {
		return
	}
	if f := unsupportedAccess(body.AgentAccess, body.Grants); f != "" {
		invalidField(w, r, http.StatusUnprocessableEntity, f, accessMessage)
		return
	}
	if body.Password == nil {
		invalidField(w, r, http.StatusBadRequest, "password", "The body is not valid.")
		return
	}
	in := identity.NewAccount{Username: body.Username, Role: string(body.Role), Password: *body.Password}
	if v, err := body.DisplayName.Get(); err == nil {
		in.DisplayName = &v
	}
	u, err := svc.Accounts.Create(r.Context(), in)
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, userJSON(u))
	case errors.Is(err, identity.ErrInvalidInput):
		invalidField(w, r, http.StatusUnprocessableEntity, "password", passwordRule)
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The body is not valid.", nil)
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, codeConflict, "That username is taken.", map[string]any{"field": "username"})
	default:
		h.storeFailure(w, r, "create user", err)
	}
}

func (h accountHandlers) getUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	u, err := svc.Accounts.Get(r.Context(), r.PathValue("userId"))
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, userJSON(u))
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such user.", nil)
	default:
		h.storeFailure(w, r, "read user", err)
	}
}

func (h accountHandlers) updateUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.UserUpdate
	if !decode(w, r, &body) {
		return
	}
	if f := unsupportedAccess(body.AgentAccess, body.Grants); f != "" {
		invalidField(w, r, http.StatusUnprocessableEntity, f, accessMessage)
		return
	}
	p := identity.AccountPatch{Disabled: body.Disabled, Password: body.Password}
	if body.Role != nil {
		role := string(*body.Role)
		p.Role = &role
	}
	if body.DisplayName.IsSpecified() {
		p.SetDisplayName = true
		if v, err := body.DisplayName.Get(); err == nil {
			p.DisplayName = &v
		}
	}
	if !p.SetDisplayName && p.Role == nil && p.Disabled == nil && p.Password == nil && body.AgentAccess == nil && body.Grants == nil {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	u, err := svc.Accounts.Update(r.Context(), r.PathValue("userId"), p)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, userJSON(u))
	case errors.Is(err, identity.ErrInvalidInput):
		invalidField(w, r, http.StatusUnprocessableEntity, "password", passwordRule)
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The body is not valid.", nil)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such user.", nil)
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, codeConflict, "The last enabled administrator can't be demoted or disabled.", nil)
	default:
		h.storeFailure(w, r, "change user", err)
	}
}

func (h accountHandlers) deleteUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	err := svc.Accounts.Delete(r.Context(), r.PathValue("userId"))
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such user.", nil)
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, codeConflict, "The last enabled administrator can't be deleted.", nil)
	default:
		h.storeFailure(w, r, "delete user", err)
	}
}

// clientPrefix is the caller's network: the /24 of an IPv4 address or the
// /48 of an IPv6 one. It keys rate limits and is kept with a session; the
// full address is not. Behind a proxy it is the proxy's network until
// trusted proxies arrive (T09.8).
func clientPrefix(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	bits := 48
	if addr.Is4() {
		bits = 24
	}
	pfx, err := addr.Prefix(bits)
	if err != nil {
		return ""
	}
	return pfx.String()
}

func sessionJSON(s store.Session, current string) gen.Session {
	out := gen.Session{
		Id:         s.ID,
		Current:    s.ID == current,
		CreatedAt:  apitime.New(s.CreatedAt),
		LastSeenAt: apitime.New(s.LastSeenAt),
		ExpiresAt:  apitime.New(s.ExpiresAt()),
		UserAgent:  nullable.NewNullNullable[string](),
	}
	if s.UserAgent != "" {
		out.UserAgent = nullable.NewNullableWithValue(s.UserAgent)
	}
	kind := gen.SessionKind(s.Kind)
	out.Kind = &kind
	out.DeviceLabel = nullable.NewNullNullable[string]()
	if s.DeviceLabel != "" {
		out.DeviceLabel = nullable.NewNullableWithValue(s.DeviceLabel)
	}
	out.IpPrefix = nullable.NewNullNullable[string]()
	if s.IPPrefix != "" {
		out.IpPrefix = nullable.NewNullableWithValue(s.IPPrefix)
	}
	return out
}

// agentAccess follows the role until per-user access arrives (T09.6):
// administrators see every agent, other users none yet.
func agentAccess(role string) gen.AgentAccess {
	return gen.AgentAccess{All: role == store.RoleAdmin, AgentIds: []gen.Id{}}
}

func displayName(name *string) nullable.Nullable[string] {
	if name == nil {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(*name)
}

func sessionUserJSON(u store.User) *gen.SessionUser {
	return &gen.SessionUser{
		Id:          u.ID,
		Username:    u.Username,
		DisplayName: displayName(u.DisplayName),
		Role:        gen.Role(u.Role),
		Permissions: identity.Permissions(u.Role),
		AgentAccess: agentAccess(u.Role),
	}
}

func userJSON(u store.User) gen.User {
	out := gen.User{
		Id:           u.ID,
		Username:     u.Username,
		DisplayName:  displayName(u.DisplayName),
		Role:         gen.Role(u.Role),
		Disabled:     u.Disabled,
		AgentAccess:  agentAccess(u.Role),
		Grants:       []gen.Permission{},
		TotpEnabled:  false,
		CreatedAt:    apitime.New(u.CreatedAt),
		UpdatedAt:    apitime.New(u.UpdatedAt),
		LastSignInAt: nullable.NewNullNullable[gen.Timestamp](),
	}
	if u.LastSignInAt != nil {
		out.LastSignInAt = nullable.NewNullableWithValue(apitime.New(*u.LastSignInAt))
	}
	return out
}

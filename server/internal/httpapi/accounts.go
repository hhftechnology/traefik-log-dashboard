package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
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
	listRolesRoute      = http.MethodGet + " " + BaseURL + "/roles"
)

// signedOut reports whether an operation is served without a session once
// setup is complete: the ones open before setup, and sign-in itself.
func signedOut(pattern string) bool {
	return openBeforeSetup[pattern] || pattern == signInRoute || pattern == completeSignInRoute || signedOutAuth[pattern]
}

// AccountsProvider returns the account service, or nil while it is not
// ready (the store has not opened); the API then answers 503.
type AccountsProvider func() *identity.Service

// requireAuth admits a request only with a credential the authenticator
// accepts. It puts the caller in the context, where handlers read it with
// auth.FromContext, and marks the answer as not to be cached.
func requireAuth(authn auth.Authenticator, log *slog.Logger, next http.Handler) http.Handler {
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
	svc     AccountsProvider
	log     *slog.Logger
	changes *policy.Changes
}

func (h accountHandlers) routes() map[string]http.HandlerFunc {
	m := h.secondFactorRoutes()
	maps.Copy(m, map[string]http.HandlerFunc{
		signInRoute:         h.signIn,
		listSessionsRoute:   h.listSessions,
		currentSessionRoute: h.currentSession,
		signOutRoute:        h.signOut,
		revokeSessionRoute:  h.revokeSession,
		changePasswordRoute: h.changePassword,
		listUsersRoute:      h.listUsers,
		createUserRoute:     h.createUser,
		getUserRoute:        h.getUser,
		updateUserRoute:     h.updateUser,
		deleteUserRoute:     h.deleteUser,
		listRolesRoute:      listRoles,

		listTokensRoute:          h.listTokens,
		createTokenRoute:         h.createToken,
		revokeTokenRoute:         h.revokeToken,
		revokeOtherSessionsRoute: h.revokeOtherSessions,
		listUserSessionsRoute:    h.listUserSessions,
		revokeUserSessionRoute:   h.revokeUserSession,
	})
	return m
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
	case deref(body.TotpCode) != "" && deref(body.RecoveryCode) != "":
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, oneCodeMessage, nil)
		return
	}
	in, err := svc.Login.SignIn(r.Context(), identity.SignInAttempt{
		Client: clientPrefix(r), Username: body.Username, Password: *body.Password, UserAgent: r.UserAgent(),
		TOTPCode: deref(body.TotpCode), RecoveryCode: deref(body.RecoveryCode),
	})
	switch {
	case err != nil:
		if !h.signInFailure(w, r, err) {
			h.storeFailure(w, r, "sign-in", err)
		}
	case in.Pending != nil:
		pendingSignIn(w, r, svc, in.Pending)
	default:
		h.signedIn(w, r, svc, in)
	}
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
	var access store.UserAccess
	if err == nil {
		access, err = svc.Access.Get(r.Context(), p.ID)
	}
	if i < 0 || errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return
	}
	if err != nil {
		h.storeFailure(w, r, "read user", err)
		return
	}
	out := sessionJSON(list[i], p.SessionID)
	out.User = sessionUserJSON(u, access)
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
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.Logout, TargetID: p.SessionID})
	err := svc.Sessions.Revoke(ctx, p.ID, p.SessionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.storeFailure(w, r, "sign-out", err)
		return
	}
	h.changed(p.ID)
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
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.SessionRevoked, TargetID: r.PathValue("sessionId"),
		Details: audit.Details{UserID: p.ID, Scope: "one"}})
	err := svc.Sessions.Revoke(ctx, p.ID, r.PathValue("sessionId"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such session of yours.", nil)
	case err != nil:
		h.storeFailure(w, r, "revoke session", err)
	default:
		h.changed(p.ID)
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
		h.changed(p.ID) // the user's other sessions ended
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
const passwordRule = "The password must be at least 15 characters (8 with an authenticator) and at most 1024 bytes."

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
		access, err := svc.Access.Get(r.Context(), u.ID)
		switch {
		case errors.Is(err, store.ErrNotFound): // deleted meanwhile
			continue
		case err != nil:
			h.storeFailure(w, r, "list users", err)
			return
		}
		page.Items = append(page.Items, userJSON(u, access))
	}
	writeJSON(w, http.StatusOK, page)
}

func (h accountHandlers) createUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.UserCreate
	if !decode(w, r, &body) {
		return
	}
	if body.Password == nil {
		invalidField(w, r, http.StatusBadRequest, "password", "The body is not valid.")
		return
	}
	access, field := accessFromBody(store.UserAccess{}, body.AgentAccess, body.Grants)
	if field != "" {
		invalidField(w, r, http.StatusUnprocessableEntity, field, accessRule)
		return
	}
	in := identity.NewAccount{Username: body.Username, Role: string(body.Role), Password: *body.Password}
	if v, err := body.DisplayName.Get(); err == nil {
		in.DisplayName = &v
	}
	u, err := svc.Accounts.Create(r.Context(), in)
	switch {
	case err == nil:
	case errors.Is(err, identity.ErrInvalidInput):
		invalidField(w, r, http.StatusUnprocessableEntity, "password", passwordRule)
		return
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The body is not valid.", nil)
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, codeConflict, "That username is taken.", map[string]any{"field": "username"})
		return
	default:
		h.storeFailure(w, r, "create user", err)
		return
	}
	// A new user has no agents and no grants; only what the body asks
	// for is added.
	grants := audit.Attach(r.Context(), accessEntries(u.ID, store.UserAccess{}, access)...)
	if err := svc.Access.Set(grants, u.ID, access, callerID(r), time.Now()); err != nil {
		// Without its access the user is not what was asked for: remove it.
		_ = svc.Accounts.Delete(r.Context(), u.ID)
		h.storeFailure(w, r, "set user access", err)
		return
	}
	writeJSON(w, http.StatusCreated, userJSON(u, access))
}

func (h accountHandlers) getUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	id := r.PathValue("userId")
	u, err := svc.Accounts.Get(r.Context(), id)
	var access store.UserAccess
	if err == nil {
		access, err = svc.Access.Get(r.Context(), id)
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, userJSON(u, access))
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
	changesUser := p.SetDisplayName || p.Role != nil || p.Disabled != nil || p.Password != nil
	changesAccess := body.AgentAccess != nil || body.Grants != nil
	if !changesUser && !changesAccess {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	if _, field := accessFromBody(store.UserAccess{}, body.AgentAccess, body.Grants); field != "" {
		invalidField(w, r, http.StatusUnprocessableEntity, field, accessRule)
		return
	}
	id := r.PathValue("userId")
	var (
		u   store.User
		err error
	)
	if changesUser {
		u, err = svc.Accounts.Update(r.Context(), id, p)
	} else {
		u, err = svc.Accounts.Get(r.Context(), id)
	}
	if err == nil {
		// Open streams of the user re-check at once, whatever changed.
		defer h.changed(id)
	}
	switch {
	case err == nil:
	case errors.Is(err, identity.ErrInvalidInput):
		invalidField(w, r, http.StatusUnprocessableEntity, "password", passwordRule)
		return
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The body is not valid.", nil)
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such user.", nil)
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, codeConflict, "The last enabled administrator can't be demoted or disabled.", nil)
		return
	default:
		h.storeFailure(w, r, "change user", err)
		return
	}
	access, err := svc.Access.Get(r.Context(), id)
	if err == nil && changesAccess {
		// Fields the body leaves out keep their value.
		old := access
		access, _ = accessFromBody(access, body.AgentAccess, body.Grants)
		grants := audit.Attach(r.Context(), accessEntries(id, old, access)...)
		err = svc.Access.Set(grants, id, access, callerID(r), time.Now())
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, userJSON(u, access))
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such user.", nil)
	default:
		h.storeFailure(w, r, "change user access", err)
	}
}

func (h accountHandlers) deleteUser(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	id := r.PathValue("userId")
	err := svc.Accounts.Delete(r.Context(), id)
	switch {
	case err == nil:
		h.changed(id)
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
// full address is not. Behind a trusted proxy (DASHBOARD_TRUSTED_PROXIES)
// it is the network of the client the proxy forwarded for; otherwise the
// peer's.
func clientPrefix(r *http.Request) string {
	addr, ok := proxyheaders.ClientFrom(r)
	if !ok {
		return ""
	}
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

func displayName(name *string) nullable.Nullable[string] {
	if name == nil {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(*name)
}

func sessionUserJSON(u store.User, a store.UserAccess) *gen.SessionUser {
	return &gen.SessionUser{
		Id:          u.ID,
		Username:    u.Username,
		DisplayName: displayName(u.DisplayName),
		Role:        gen.Role(u.Role),
		Permissions: permissionsJSON(subjectOf(u, a).Permissions()),
		AgentAccess: agentAccessJSON(u, a),
	}
}

func userJSON(u store.User, a store.UserAccess) gen.User {
	out := gen.User{
		Id:           u.ID,
		Username:     u.Username,
		DisplayName:  displayName(u.DisplayName),
		Role:         gen.Role(u.Role),
		Disabled:     u.Disabled,
		AgentAccess:  agentAccessJSON(u, a),
		Grants:       permissionsJSON(a.Grants),
		TotpEnabled:  u.SecondFactor,
		CreatedAt:    apitime.New(u.CreatedAt),
		UpdatedAt:    apitime.New(u.UpdatedAt),
		LastSignInAt: nullable.NewNullNullable[gen.Timestamp](),
	}
	if u.LastSignInAt != nil {
		out.LastSignInAt = nullable.NewNullableWithValue(apitime.New(*u.LastSignInAt))
	}
	return out
}

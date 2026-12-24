package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// OpenID Connect routes as the generated server registers them.
const (
	authMethodsRoute    = http.MethodGet + " " + BaseURL + "/auth/methods"
	oidcStartRoute      = http.MethodGet + " " + BaseURL + "/auth/oidc/start"
	oidcCallbackRoute   = http.MethodGet + " " + BaseURL + "/auth/oidc/callback"
	oidcSignOutRoute    = http.MethodPost + " " + BaseURL + "/auth/oidc/sign-out"
	mobileExchangeRoute = http.MethodPost + " " + BaseURL + "/auth/mobile/exchange"
)

// signedOutAuth are the sign-in operations served without a session once
// setup is complete. Starting a link checks the session itself.
var signedOutAuth = map[string]bool{
	authMethodsRoute:    true,
	oidcStartRoute:      true,
	oidcCallbackRoute:   true,
	mobileExchangeRoute: true,
}

// flowCookieMaxAge keeps the flow cookie as long as the pending sign-in.
const flowCookieMaxAge = int(identity.PendingTTL / 1e9)

// oidcHandlers serves the sign-in methods, OpenID Connect sign-in in the
// browser and for the mobile app, and sign-out at the provider.
type oidcHandlers struct {
	svc     AccountsProvider
	log     *slog.Logger
	changes *policy.Changes
}

func (h oidcHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		authMethodsRoute:    h.methods,
		oidcStartRoute:      h.start,
		oidcCallbackRoute:   h.callback,
		oidcSignOutRoute:    h.signOut,
		mobileExchangeRoute: h.exchange,
	}
}

func (h oidcHandlers) accounts() accountHandlers { return accountHandlers(h) }

// provider returns the account service and its OpenID Connect sign-in, or
// answers 503 or 404.
func (h oidcHandlers) provider(w http.ResponseWriter, r *http.Request) (*identity.Service, *identity.OIDC) {
	svc := h.accounts().service(w, r)
	if svc == nil {
		return nil, nil
	}
	if svc.OIDC == nil {
		writeError(w, r, http.StatusNotFound, codeNotFound, "OpenID Connect sign-in is not configured.", nil)
		return nil, nil
	}
	return svc, svc.OIDC
}

func (h oidcHandlers) methods(w http.ResponseWriter, r *http.Request) {
	svc := h.accounts().service(w, r)
	if svc == nil {
		return
	}
	var out gen.AuthMethods
	out.Local = true
	if svc.OIDC != nil {
		out.Oidc.Enabled, out.Oidc.Available = true, svc.OIDC.Available()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (h oidcHandlers) start(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	svc, o := h.provider(w, r)
	if o == nil {
		return
	}
	q := r.URL.Query()
	in := identity.StartRequest{Client: clientPrefix(r), Kind: q.Get("client"), ReturnTo: q.Get("returnTo"),
		AppChallenge: q.Get("appChallenge"), AppRedirect: q.Get("redirect"), AppState: q.Get("appState")}
	if in.Kind == "" {
		in.Kind = store.OIDCClientWeb
	}
	switch q.Get("intent") {
	case "", "sign-in":
	case "link":
		p, err := svc.Sessions.Authenticate(r)
		if errors.Is(err, auth.ErrUnauthenticated) {
			writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first to link an account.", nil)
			return
		}
		if err != nil {
			writeUnavailable(w, r, h.log, err)
			return
		}
		in.LinkUserID = p.ID
	default:
		invalidField(w, r, http.StatusBadRequest, "intent", "The request is not valid.")
		return
	}
	started, err := o.Start(r.Context(), in)
	var limited *identity.RateLimitError
	var field *identity.FieldError
	switch {
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
	case errors.As(err, &field):
		invalidField(w, r, http.StatusBadRequest, field.Field, "The request is not valid.")
	case errors.Is(err, identity.ErrOIDCUnavailable):
		w.Header().Set("Retry-After", "30")
		writeError(w, r, http.StatusServiceUnavailable, codeUnavailable,
			"The sign-in provider can't be reached; sign in with a local account.", nil)
	case err != nil:
		h.accounts().storeFailure(w, r, "start OpenID Connect sign-in", err)
	default:
		svc.Sessions.SetFlowCookie(w, r, started.Binding, flowCookieMaxAge)
		http.Redirect(w, r, started.AuthURL, http.StatusFound)
	}
}

func (h oidcHandlers) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The URL holds the code and the state; no page that follows gets it
	// as a referrer.
	w.Header().Set("Referrer-Policy", "no-referrer")
	svc, o := h.provider(w, r)
	if o == nil {
		return
	}
	q := r.URL.Query()
	prev, hadPrev := svc.Sessions.Previous(r)
	out, err := o.Finish(r.Context(), identity.Callback{
		State: q.Get("state"), Code: q.Get("code"), Error: q.Get("error"), Issuer: q.Get("iss"),
		Binding: svc.Sessions.FlowCookie(r), Client: clientPrefix(r), UserAgent: r.UserAgent(),
	})
	svc.Sessions.ClearFlowCookie(w, r)
	var limited *identity.RateLimitError
	switch {
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
		return
	case errors.Is(err, identity.ErrOIDCState):
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "This sign-in has expired or was already used; start again.", nil)
		return
	case err != nil && out.Redirect == "":
		h.accounts().storeFailure(w, r, "finish OpenID Connect sign-in", err)
		return
	}
	if out.UserID != "" {
		// Groups may have changed the user's role; open streams re-check.
		h.accounts().changed(out.UserID)
	}
	if out.SignedIn != nil {
		// As with a password sign-in, the session this browser had ends.
		if hadPrev {
			_ = svc.Sessions.Revoke(r.Context(), prev.UserID, prev.ID)
		}
		svc.Sessions.SetCookie(w, r, out.SignedIn.Secret, out.SignedIn.Session)
	}
	http.Redirect(w, r, out.Redirect, http.StatusFound)
}

func (h oidcHandlers) signOut(w http.ResponseWriter, r *http.Request) {
	svc := h.accounts().service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	out := gen.SignOutResult{RedirectUrl: nullable.NewNullNullable[string]()}
	if svc.OIDC != nil {
		u, err := svc.OIDC.SignOutURL(r.Context(), p.ID)
		if err != nil {
			h.accounts().storeFailure(w, r, "sign-out", err)
			return
		}
		if u != "" {
			out.RedirectUrl = nullable.NewNullableWithValue(u)
		}
	}
	ctx := audit.Attach(r.Context(), audit.Entry{Action: audit.Logout, TargetID: p.SessionID})
	if err := svc.Sessions.Revoke(ctx, p.ID, p.SessionID); err != nil && !errors.Is(err, store.ErrNotFound) {
		h.accounts().storeFailure(w, r, "sign-out", err)
		return
	}
	svc.Sessions.ClearCookie(w, r)
	writeJSON(w, http.StatusOK, out)
}

func (h oidcHandlers) exchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	svc, o := h.provider(w, r)
	if o == nil {
		return
	}
	var body gen.MobileExchange
	if !decode(w, r, &body) {
		return
	}
	in := identity.AppExchange{DeviceName: body.DeviceName, Client: clientPrefix(r), UserAgent: r.UserAgent()}
	if body.AppCode != nil {
		in.Code = *body.AppCode
	}
	if body.AppVerifier != nil {
		in.Verifier = *body.AppVerifier
	}
	in2, err := o.Exchange(r.Context(), in)
	var limited *identity.RateLimitError
	var field *identity.FieldError
	switch {
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
	case errors.As(err, &field):
		invalidField(w, r, http.StatusBadRequest, field.Field, "The body is not valid.")
	case errors.Is(err, identity.ErrAppCode):
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "The sign-in code is not valid; sign in again.", nil)
	case err != nil:
		h.accounts().storeFailure(w, r, "exchange app code", err)
	default:
		access, err := svc.Access.Get(r.Context(), in2.User.ID)
		if err != nil {
			h.accounts().storeFailure(w, r, "read access", err)
			return
		}
		s := sessionJSON(in2.Session, in2.Session.ID)
		s.User = sessionUserJSON(in2.User, access)
		writeJSON(w, http.StatusCreated, gen.MobileSession{Token: &in2.Secret, Session: s})
	}
}

package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Error codes of second factors.
const (
	codeSecondFactorInvalid = "second_factor_invalid"
	codeSignInExpired       = "sign_in_expired"
)

// Second-factor routes as the generated server registers them.
const (
	completeSignInRoute  = http.MethodPost + " " + BaseURL + "/sessions/second-factor"
	getOwnTotpRoute      = http.MethodGet + " " + BaseURL + "/me/totp"
	startTotpRoute       = http.MethodPost + " " + BaseURL + "/me/totp"
	confirmTotpRoute     = http.MethodPost + " " + BaseURL + "/me/totp/confirm"
	disableTotpRoute     = http.MethodPost + " " + BaseURL + "/me/totp/disable"
	regenerateCodesRoute = http.MethodPost + " " + BaseURL + "/me/recovery-codes"
	resetUserTotpRoute   = http.MethodDelete + " " + BaseURL + "/users/{userId}/totp"
)

const (
	codeMessage            = "The authenticator or recovery code is wrong."
	oneCodeMessage         = "Send one of totpCode or recoveryCode."
	expiredMessage         = "The sign-in expired; sign in again."
	keyUnavailableMessage  = "Authenticator codes can't be checked now; the server's secret key is not loaded."
	noAuthenticatorMessage = "This account has no authenticator for that."
)

func (h accountHandlers) secondFactorRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		completeSignInRoute:  h.completeSignIn,
		getOwnTotpRoute:      h.getOwnTotp,
		startTotpRoute:       h.startTotp,
		confirmTotpRoute:     h.confirmTotp,
		disableTotpRoute:     h.disableTotp,
		regenerateCodesRoute: h.regenerateCodes,
		resetUserTotpRoute:   h.resetUserTotp,
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// keyUnavailable answers a second-factor operation the server can't do
// without its secret key. The factor is never skipped.
func (h accountHandlers) keyUnavailable(w http.ResponseWriter, r *http.Request) {
	h.log.WarnContext(r.Context(), "authenticator code refused: secret key not loaded", "request_id", RequestIDFrom(r.Context()))
	w.Header().Set("Retry-After", "60")
	writeError(w, r, http.StatusServiceUnavailable, codeUnavailable, keyUnavailableMessage, nil)
}

// signInFailure answers an error of either sign-in step; it reports false
// for an error it has no answer for.
func (h accountHandlers) signInFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	var limited *identity.RateLimitError
	switch {
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
	case errors.Is(err, identity.ErrSignInFailed):
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "The username or password is wrong.", nil)
	case errors.Is(err, identity.ErrSecondFactorFailed):
		writeError(w, r, http.StatusUnauthorized, codeSecondFactorInvalid, codeMessage, nil)
	case errors.Is(err, identity.ErrChallengeInvalid):
		writeError(w, r, http.StatusUnauthorized, codeSignInExpired, expiredMessage, nil)
	case errors.Is(err, identity.ErrNoSecretKey):
		h.keyUnavailable(w, r)
	default:
		return false
	}
	return true
}

// signedIn sets the session cookie, ends the session the browser had
// before, and answers 201 with the new session and the user's access.
func (h accountHandlers) signedIn(w http.ResponseWriter, r *http.Request, svc *identity.Service, in identity.SignedIn) {
	access, err := svc.Access.Get(r.Context(), in.User.ID)
	if err != nil {
		_ = svc.Sessions.Revoke(r.Context(), in.User.ID, in.Session.ID)
		h.storeFailure(w, r, "read user access", err)
		return
	}
	// A new sign-in replaces the session this browser had, so a session
	// planted before sign-in never becomes the one that holds privileges.
	if prev, ok := svc.Sessions.Previous(r); ok {
		_ = svc.Sessions.Revoke(r.Context(), prev.UserID, prev.ID)
		h.changed(prev.UserID)
	}
	svc.Sessions.SetCookie(w, r, in.Secret, in.Session)
	out := sessionJSON(in.Session, in.Session.ID)
	out.User = sessionUserJSON(in.User, access)
	writeJSON(w, http.StatusCreated, out)
}

// pendingSignIn sets the challenge cookie and answers 202.
func pendingSignIn(w http.ResponseWriter, r *http.Request, svc *identity.Service, p *identity.Pending) {
	svc.Sessions.SetChallengeCookie(w, r, p.Secret, time.Until(p.ExpiresAt))
	writeJSON(w, http.StatusAccepted, gen.SignInChallenge{
		SecondFactor: "required",
		Methods:      []gen.SignInChallengeMethods{"totp", "recoveryCode"},
		ExpiresAt:    apitime.New(p.ExpiresAt),
	})
}

func (h accountHandlers) completeSignIn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.SecondFactorRequest
	if !decode(w, r, &body) {
		return
	}
	totp, recovery := deref(body.TotpCode), deref(body.RecoveryCode)
	if (totp == "") == (recovery == "") {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, oneCodeMessage, nil)
		return
	}
	secret, ok := svc.Sessions.ChallengeSecret(r)
	if !ok {
		writeError(w, r, http.StatusUnauthorized, codeSignInExpired, expiredMessage, nil)
		return
	}
	in, err := svc.Login.CompleteSignIn(r.Context(), identity.SecondStep{
		Challenge: secret, Client: clientPrefix(r), UserAgent: r.UserAgent(), TOTPCode: totp, RecoveryCode: recovery,
	})
	if err != nil {
		if errors.Is(err, identity.ErrChallengeInvalid) {
			svc.Sessions.ClearChallengeCookie(w, r)
		}
		if !h.signInFailure(w, r, err) {
			h.storeFailure(w, r, "second sign-in step", err)
		}
		return
	}
	svc.Sessions.ClearChallengeCookie(w, r)
	h.signedIn(w, r, svc, in)
}

func totpStatusJSON(st identity.TOTPStatus) gen.TotpStatus {
	out := gen.TotpStatus{
		Enabled:                st.Enabled,
		EnrollmentPending:      st.EnrollmentPending,
		RecoveryCodesRemaining: st.RecoveryCodesLeft,
		ConfirmedAt:            nullable.NewNullNullable[gen.Timestamp](),
		RecoveryCodeUsedAt:     nullable.NewNullNullable[gen.Timestamp](),
	}
	if st.ConfirmedAt != nil {
		out.ConfirmedAt = nullable.NewNullableWithValue(apitime.New(*st.ConfirmedAt))
	}
	if st.RecoveryCodeUsedAt != nil {
		out.RecoveryCodeUsedAt = nullable.NewNullableWithValue(apitime.New(*st.RecoveryCodeUsedAt))
	}
	return out
}

func (h accountHandlers) getOwnTotp(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	st, err := svc.Login.SecondFactorStatus(r.Context(), p.ID)
	if err != nil {
		h.storeFailure(w, r, "read authenticator", err)
		return
	}
	writeJSON(w, http.StatusOK, totpStatusJSON(st))
}

// accountFailure answers an error of an operation on the caller's own
// second factor, where wrong input is a 422 naming the field.
func (h accountHandlers) accountFailure(w http.ResponseWriter, r *http.Request, what, codeField string, err error) {
	var limited *identity.RateLimitError
	switch {
	case errors.As(err, &limited):
		writeRateLimited(w, r, limited)
	case errors.Is(err, identity.ErrWrongPassword):
		invalidField(w, r, http.StatusUnprocessableEntity, "password", "The password is wrong.")
	case errors.Is(err, identity.ErrPasswordNeedsSecondFactor):
		invalidField(w, r, http.StatusUnprocessableEntity, "password",
			"Change the password to one of at least 15 characters before removing the authenticator.")
	case errors.Is(err, identity.ErrSecondFactorFailed):
		invalidField(w, r, http.StatusUnprocessableEntity, codeField, codeMessage)
	case errors.Is(err, identity.ErrNoEnrollment):
		writeError(w, r, http.StatusConflict, codeConflict, noAuthenticatorMessage, nil)
	case errors.Is(err, identity.ErrEnrollmentChanged):
		writeError(w, r, http.StatusConflict, codeConflict, "Another authenticator enrollment started; use its code.", nil)
	case errors.Is(err, identity.ErrNoSecretKey):
		h.keyUnavailable(w, r)
	default:
		h.storeFailure(w, r, what, err)
	}
}

func (h accountHandlers) startTotp(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	var body gen.TotpEnrollmentRequest
	if !decode(w, r, &body) {
		return
	}
	if deref(body.Password) == "" {
		invalidField(w, r, http.StatusBadRequest, "password", "The body is not valid.")
		return
	}
	e, err := svc.Login.BeginTOTP(r.Context(), p.ID, clientPrefix(r), *body.Password)
	if err != nil {
		h.accountFailure(w, r, "start authenticator enrollment", "password", err)
		return
	}
	writeJSON(w, http.StatusCreated, gen.TotpEnrollment{Secret: &e.Secret, OtpauthUri: e.URI, ExpiresAt: apitime.New(e.ExpiresAt)})
}

func (h accountHandlers) confirmTotp(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	var body gen.TotpCodeRequest
	if !decode(w, r, &body) {
		return
	}
	if deref(body.TotpCode) == "" {
		invalidField(w, r, http.StatusBadRequest, "totpCode", "The body is not valid.")
		return
	}
	codes, err := svc.Login.ConfirmTOTP(r.Context(), p.ID, p.SessionID, clientPrefix(r), *body.TotpCode)
	if err != nil {
		h.accountFailure(w, r, "confirm authenticator", "totpCode", err)
		return
	}
	h.changed(p.ID) // the user's other sessions ended
	writeJSON(w, http.StatusOK, gen.RecoveryCodes{Codes: codes})
}

func (h accountHandlers) disableTotp(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	var body gen.TotpDisableRequest
	if !decode(w, r, &body) {
		return
	}
	totp, recovery := deref(body.TotpCode), deref(body.RecoveryCode)
	switch {
	case deref(body.Password) == "":
		invalidField(w, r, http.StatusBadRequest, "password", "The body is not valid.")
		return
	case totp != "" && recovery != "":
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, oneCodeMessage, nil)
		return
	}
	field := "totpCode"
	if recovery != "" {
		field = "recoveryCode"
	}
	if err := svc.Login.DisableTOTP(r.Context(), p.ID, clientPrefix(r), *body.Password, totp, recovery); err != nil {
		h.accountFailure(w, r, "remove authenticator", field, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h accountHandlers) regenerateCodes(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := sessionCaller(w, r)
	if !ok {
		return
	}
	var body gen.TotpCodeRequest
	if !decode(w, r, &body) {
		return
	}
	if deref(body.TotpCode) == "" {
		invalidField(w, r, http.StatusBadRequest, "totpCode", "The body is not valid.")
		return
	}
	codes, err := svc.Login.RegenerateRecoveryCodes(r.Context(), p.ID, clientPrefix(r), *body.TotpCode)
	if err != nil {
		h.accountFailure(w, r, "regenerate recovery codes", "totpCode", err)
		return
	}
	writeJSON(w, http.StatusOK, gen.RecoveryCodes{Codes: codes})
}

func (h accountHandlers) resetUserTotp(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	id := r.PathValue("userId")
	err := svc.Login.ResetSecondFactor(r.Context(), id)
	switch {
	case err == nil:
		h.changed(id) // the user's sessions ended
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such user with an authenticator.", nil)
	default:
		h.storeFailure(w, r, "reset authenticator", err)
	}
}

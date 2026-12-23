package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Error codes of first-administrator setup.
const (
	codeSetupRequired    = "setup_required"
	codeSetupCompleted   = "setup_completed"
	codeUnauthorized     = "unauthorized"
	codeValidationFailed = "validation_failed"
	codeRateLimited      = "rate_limited"
	codeUnavailable      = "unavailable"
)

// SetupService is first-administrator enrollment as the API needs it;
// *identity.Setup implements it.
type SetupService interface {
	Required(ctx context.Context) (bool, error)
	Complete(ctx context.Context, a identity.Attempt) (store.User, error)
}

// Setup routes as the generated server registers them.
const (
	setupStatusRoute   = http.MethodGet + " " + BaseURL + "/setup"
	setupCompleteRoute = http.MethodPost + " " + BaseURL + "/setup"
)

// openBeforeSetup lists the operations served before the first
// administrator exists: probes, the public version and client settings,
// and setup itself. Every other operation answers 403 setup_required.
var openBeforeSetup = map[string]bool{
	http.MethodGet + " " + BaseURL + "/health/live":     true,
	http.MethodGet + " " + BaseURL + "/health/ready":    true,
	http.MethodGet + " " + BaseURL + "/version":         true,
	http.MethodGet + " " + BaseURL + "/settings/client": true,
	setupStatusRoute:   true,
	setupCompleteRoute: true,
}

// retryUnavailableSeconds is the Retry-After sent with 503 unavailable.
const retryUnavailableSeconds = 5

// gate keeps an operation closed until setup completes. Once it has, the
// operation runs and handles authentication itself.
func gate(svc SetupService, log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		required, err := svc.Required(r.Context())
		if err != nil {
			writeUnavailable(w, r, log, err)
			return
		}
		if required {
			writeError(w, r, http.StatusForbidden, codeSetupRequired,
				"Create the first administrator first.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeUnavailable(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	log.ErrorContext(r.Context(), "setup state is not available", "request_id", RequestIDFrom(r.Context()), "error", err)
	w.Header().Set("Retry-After", strconv.Itoa(retryUnavailableSeconds))
	writeError(w, r, http.StatusServiceUnavailable, codeUnavailable, "The server cannot serve requests now.", nil)
}

// setupHandlers serves GET and POST /setup.
type setupHandlers struct {
	svc SetupService
	log *slog.Logger
}

func (h setupHandlers) status(w http.ResponseWriter, r *http.Request) {
	required, err := h.svc.Required(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	writeJSON(w, http.StatusOK, gen.SetupStatus{Required: required})
}

func (h setupHandlers) complete(w http.ResponseWriter, r *http.Request) {
	var body gen.SetupRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeRequestError(w, r, err)
		return
	}
	if field := invalidSetupField(body); field != "" {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body is not valid.", map[string]any{"field": field})
		return
	}
	u, err := h.svc.Complete(r.Context(), identity.Attempt{
		Client:   clientKey(r),
		Token:    *body.SetupToken,
		Username: body.Username,
		Password: *body.Password,
	})
	var limited *identity.RateLimitError
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, gen.SetupResult{UserId: u.ID, Username: u.Username, Role: gen.Role(u.Role)})
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(limited.RetryAfter.Seconds()))))
		writeError(w, r, http.StatusTooManyRequests, codeRateLimited, "Too many setup attempts; try again later.", nil)
	case errors.Is(err, identity.ErrSetupCompleted):
		writeError(w, r, http.StatusConflict, codeSetupCompleted, "Setup is already complete; sign in instead.", nil)
	case errors.Is(err, identity.ErrSetupToken):
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "The setup token is wrong.", nil)
	case errors.Is(err, identity.ErrInvalidInput):
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body is not valid.", nil)
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w, r, h.log, err)
	default:
		h.log.ErrorContext(r.Context(), "setup failed", "request_id", RequestIDFrom(r.Context()), "error", err)
		writeInternalError(w, r)
	}
}

// invalidSetupField names the first field outside the contract's limits.
func invalidSetupField(b gen.SetupRequest) string {
	length := utf8.RuneCountInString
	switch {
	case b.SetupToken == nil || *b.SetupToken == "" || length(*b.SetupToken) > identity.MaxTokenLen:
		return "setupToken"
	case b.Username == "" || length(b.Username) > identity.MaxUsernameLen:
		return "username"
	case b.Password == nil || identity.CheckPassword(*b.Password, false) != nil:
		return "password"
	}
	return ""
}

// clientKey is the caller's address for rate limiting: the peer, or behind
// a trusted proxy the client it forwarded for (see proxyheaders).
func clientKey(r *http.Request) string {
	if a, ok := proxyheaders.ClientFrom(r); ok {
		return a.String()
	}
	return r.RemoteAddr
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

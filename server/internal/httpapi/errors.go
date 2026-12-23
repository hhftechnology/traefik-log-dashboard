package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// Error codes the server writes. The contract's set is open; codes not
// listed there (not_implemented, method_not_allowed, payload_too_large)
// follow its rule that clients go by the HTTP status.
const (
	codeBadRequest       = "bad_request"
	codeNotFound         = "not_found"
	codeMethodNotAllowed = "method_not_allowed"
	codePayloadTooLarge  = "payload_too_large"
	codeInternal         = "internal"
	codeNotImplemented   = "not_implemented"
)

// WriteError writes the contract's Error body with the request's ID, for
// handlers that live outside this package, such as the log stream.
func WriteError(w http.ResponseWriter, r *http.Request, status int, code, message string, details map[string]any) {
	writeError(w, r, status, code, message, details)
}

// writeError writes the contract's Error body with the request's ID.
func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string, details map[string]any) {
	body := gen.Error{Error: code, Message: message, RequestId: RequestIDFrom(r.Context())}
	if details != nil {
		body.Details = &details
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeRequestError answers a request the server could not read: a body
// over the size limit, or a parameter or body that does not parse. The
// parse error's text is left out because it can echo the input.
func writeRequestError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, r, http.StatusRequestEntityTooLarge, codePayloadTooLarge,
			"The request body is larger than the server accepts.", map[string]any{"limitBytes": tooLarge.Limit})
		return
	}
	writeError(w, r, http.StatusBadRequest, codeBadRequest, "The request could not be read.", nil)
}

// responseErrorHandler answers a handler that returned an error instead of
// a response: the error is logged and the client gets a typed 500.
func responseErrorHandler(log *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeRequestError(w, r, err)
			return
		}
		log.ErrorContext(r.Context(), "handler failed", "request_id", RequestIDFrom(r.Context()), "error", err)
		writeInternalError(w, r)
	}
}

func writeInternalError(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusInternalServerError, codeInternal, "The server failed to handle the request.", nil)
}

// notImplemented answers an operation of the v1 contract that no packet has
// built yet. pattern is the route as the generated server registers it.
func notImplemented(pattern string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusNotImplemented, codeNotImplemented,
			"This operation is part of the v1 API but is not implemented yet.", map[string]any{"operation": pattern})
	}
}

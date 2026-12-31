package utils

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logger"
)

// RespondJSON sends a JSON response with the given status code.
func RespondJSON(w http.ResponseWriter, statusCode int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	if data != nil {
		if err := json.NewEncoder(w).Encode(data); err != nil {
			logger.Log.Printf("failed to encode JSON response: %v", err)
		}
	}
}

// ErrorBody is the JSON error shape of the API contract: a stable code in
// "error" and a human-readable "message".
type ErrorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// errorCodes maps HTTP statuses to the contract's error codes.
var errorCodes = map[int]string{
	http.StatusBadRequest:          "bad_request",
	http.StatusUnauthorized:        "unauthorized",
	http.StatusForbidden:           "forbidden",
	http.StatusNotFound:            "not_found",
	http.StatusConflict:            "conflict",
	http.StatusTooManyRequests:     "rate_limited",
	http.StatusInternalServerError: "internal_error",
	http.StatusServiceUnavailable:  "unavailable",
}

// ErrorCode returns the contract error code for an HTTP status.
func ErrorCode(statusCode int) string {
	if code, ok := errorCodes[statusCode]; ok {
		return code
	}
	if statusCode >= 500 {
		return "internal_error"
	}
	return "error"
}

// absolutePath matches Unix and Windows absolute paths inside a message.
var absolutePath = regexp.MustCompile(`(?:[A-Za-z]:\\|/)[^\s"'(),;]*[/\\][^\s"'(),;:]*`)

// SanitizeMessage replaces absolute file paths with their last element, so
// error responses do not reveal the agent's directory layout.
func SanitizeMessage(message string) string {
	return absolutePath.ReplaceAllStringFunc(message, func(p string) string {
		p = strings.TrimRight(p, "/\\")
		if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
			p = p[i+1:]
		}
		if p == "" {
			return "<path>"
		}
		return p
	})
}

// RespondError sends a contract error body: {"error": code, "message": text},
// with absolute paths removed from the text.
func RespondError(w http.ResponseWriter, statusCode int, message string) {
	RespondJSON(w, statusCode, ErrorBody{Error: ErrorCode(statusCode), Message: SanitizeMessage(message)})
}

// GetQueryParam retrieves a query parameter from the request
func GetQueryParam(r *http.Request, key, defaultValue string) string {
	value := r.URL.Query().Get(key)
	if value == "" {
		return defaultValue
	}
	return value
}

// GetQueryParamInt retrieves an integer query parameter from the request
func GetQueryParamInt(r *http.Request, key string, defaultValue int) int {
	value := r.URL.Query().Get(key)
	if value == "" {
		return defaultValue
	}

	intValue, err := strconv.Atoi(value)
	if err != nil {
		return defaultValue
	}

	return intValue
}

// GetQueryParamIntBounded reads an integer query parameter and keeps it in
// [minValue, maxValue]. A missing or unreadable value gives defaultValue,
// which is clamped the same way.
func GetQueryParamIntBounded(r *http.Request, key string, defaultValue, minValue, maxValue int) int {
	v := GetQueryParamInt(r, key, defaultValue)
	if v < minValue {
		return minValue
	}
	if v > maxValue {
		return maxValue
	}
	return v
}

// GetQueryParamInt64 retrieves an int64 query parameter from the request
func GetQueryParamInt64(r *http.Request, key string, defaultValue int64) int64 {
	value := r.URL.Query().Get(key)
	if value == "" {
		return defaultValue
	}

	int64Value, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return defaultValue
	}

	return int64Value
}

// GetQueryParamBool retrieves a boolean query parameter from the request
func GetQueryParamBool(r *http.Request, key string, defaultValue bool) bool {
	value := r.URL.Query().Get(key)
	if value == "" {
		return defaultValue
	}

	boolValue, err := strconv.ParseBool(value)
	if err != nil {
		return defaultValue
	}

	return boolValue
}

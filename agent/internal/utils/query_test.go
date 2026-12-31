package utils

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestErrorCodes(t *testing.T) {
	for status, want := range map[int]string{404: "not_found", 502: "internal_error", 418: "error"} {
		if got := ErrorCode(status); got != want {
			t.Errorf("ErrorCode(%d) = %s, want %s", status, got, want)
		}
	}
}

func TestSanitizeMessageKeepsNames(t *testing.T) {
	for in, want := range map[string]string{
		"open /var/log/traefik/access.log: no such file": "open access.log: no such file",
		`open C:\logs\access.log`:                        "open access.log",
		"no path here":                                   "no path here",
		"root //":                                        "root <path>",
	} {
		if got := SanitizeMessage(in); got != want {
			t.Errorf("SanitizeMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQueryParameters(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?name=x&n=-7&yes=true&bad=maybe", nil)
	if GetQueryParam(r, "name", "d") != "x" || GetQueryParam(r, "none", "d") != "d" {
		t.Error("text")
	}
	if GetQueryParamInt64(r, "n", 1) != -7 || GetQueryParamInt64(r, "bad", 1) != 1 || GetQueryParamInt64(r, "none", 2) != 2 {
		t.Error("numbers")
	}
	if !GetQueryParamBool(r, "yes", false) || GetQueryParamBool(r, "bad", false) || !GetQueryParamBool(r, "none", true) {
		t.Error("booleans")
	}
}

// A value JSON can't hold leaves a short body, never a panic.
func TestRespondJSONUnencodable(t *testing.T) {
	w := httptest.NewRecorder()
	RespondJSON(w, http.StatusOK, make(chan int))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "" {
		t.Errorf("answer %d %q", w.Code, w.Body)
	}
}

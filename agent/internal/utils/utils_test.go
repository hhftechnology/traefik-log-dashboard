package utils

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetQueryParamIntBounded(t *testing.T) {
	for _, c := range []struct {
		query string
		want  int
	}{
		{"", 100}, {"lines=50", 50}, {"lines=0", 1}, {"lines=-5", 1},
		{"lines=999999", 1000}, {"lines=abc", 100}, {"lines=1000", 1000},
	} {
		r := httptest.NewRequest(http.MethodGet, "/x?"+c.query, nil)
		if got := GetQueryParamIntBounded(r, "lines", 100, 1, 1000); got != c.want {
			t.Errorf("%q: got %d, want %d", c.query, got, c.want)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	if got := GetQueryParamIntBounded(r, "lines", 5000, 1, 1000); got != 1000 {
		t.Errorf("default above max: %d", got)
	}
}

func TestRespondErrorShape(t *testing.T) {
	w := httptest.NewRecorder()
	RespondError(w, http.StatusInternalServerError, `open /var/log/traefik/access.log: no such file or directory`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", w.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 2 || body["error"] != "internal_error" {
		t.Fatalf("body %v", body)
	}
	if body["message"] != "open access.log: no such file or directory" {
		t.Fatalf("message %q", body["message"])
	}
}

func TestSanitizeMessage(t *testing.T) {
	for in, want := range map[string]string{
		"stat /logs/a/b.log: denied":              "stat b.log: denied",
		`open C:\logs\traefik\access.log: denied`: "open access.log: denied",
		"read /data/x.log and /data/y.log":        "read x.log and y.log",
		"filename parameter is required":          "filename parameter is required",
		"bad value 1/2":                           "bad value 1/2",
		"lstat /var/log/: not a file":             "lstat log: not a file",
	} {
		if got := SanitizeMessage(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if strings.Contains(SanitizeMessage("x /a/b/c"), "/") {
		t.Error("path kept")
	}
}

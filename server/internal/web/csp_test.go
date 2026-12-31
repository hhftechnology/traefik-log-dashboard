package web

import (
	"strings"
	"testing"
)

func TestIndexSecurityHeaders(t *testing.T) {
	h := newTestHandler(t, "/logs")
	for _, p := range []string{"/logs/", "/logs/settings/alerts"} {
		rec := get(t, h, p)
		if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
			t.Errorf("%s: X-Frame-Options %q", p, got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy(nil) {
			t.Errorf("%s: Content-Security-Policy %q", p, got)
		}
	}
}

func TestContentSecurityPolicy(t *testing.T) {
	none := contentSecurityPolicy(nil)
	for _, want := range []string{"script-src 'self';", "connect-src 'self';", "img-src 'self' data: blob:;", "object-src 'none';", "frame-ancestors 'self'"} {
		if !strings.Contains(none, want) {
			t.Errorf("policy lacks %q: %s", want, none)
		}
	}
	with := contentSecurityPolicy([]string{"https://tiles.example.com"})
	for _, want := range []string{"script-src 'self';", "connect-src 'self' https://tiles.example.com;", "img-src 'self' data: blob: https://tiles.example.com;"} {
		if !strings.Contains(with, want) {
			t.Errorf("policy lacks %q: %s", want, with)
		}
	}
}

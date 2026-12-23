package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestRateLimitIgnoresSpoofedXFF(t *testing.T) {
	h := RateLimit(3)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	limited := 0
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/logs/access", nil)
		req.RemoteAddr = "203.0.113.9:4000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.0.0.%d", i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited != 7 {
		t.Fatalf("one peer forging X-Forwarded-For: %d of 10 limited, want 7", limited)
	}
}

func TestClientIPTrustedProxies(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.0.2.10/32"), netip.MustParsePrefix("fd00::/8")}
	cases := []struct {
		name, peer string
		xff        []string
		want       string
	}{
		{"untrusted peer ignores the header", "203.0.113.1:1", []string{"198.51.100.1"}, "203.0.113.1"},
		{"trusted peer, one hop", "10.0.0.2:1", []string{"198.51.100.1"}, "198.51.100.1"},
		{"forged left entry skipped", "10.0.0.2:1", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"chain of trusted proxies", "10.0.0.2:1", []string{"198.51.100.1, 192.0.2.10", "10.9.9.9"}, "198.51.100.1"},
		{"all hops trusted", "10.0.0.2:1", []string{"10.1.1.1"}, "10.1.1.1"},
		{"no header", "10.0.0.2:1", nil, "10.0.0.2"},
		{"garbage keeps the last readable hop", "10.0.0.2:1", []string{"198.51.100.1, junk, 10.3.3.3"}, "10.3.3.3"},
		{"ipv6 and mapped", "[fd00::1]:1", []string{"::ffff:198.51.100.9"}, "198.51.100.9"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = c.peer
		for _, v := range c.xff {
			req.Header.Add("X-Forwarded-For", v)
		}
		if got := ClientIP(req, trusted); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

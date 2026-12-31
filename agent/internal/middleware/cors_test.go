package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCORSNoWildcardByDefault(t *testing.T) {
	t.Setenv("CORS_ALLOW_ORIGIN", "")
	cfg := DefaultCORSConfig()
	h := CORS(cfg)(noopHandler)
	for _, method := range []string{http.MethodGet, http.MethodOptions} {
		req := httptest.NewRequest(method, "/api/logs/access", nil)
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Access-Control-Request-Method", "GET")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		for k := range rec.Header() {
			if len(k) > 12 && k[:12] == "Access-Contr" {
				t.Fatalf("%s: CORS header %s sent with no origin configured", method, k)
			}
		}
	}
}

func TestCORSExplicitOrigins(t *testing.T) {
	t.Setenv("CORS_ALLOW_ORIGIN", "https://a.example, https://b.example/")
	h := CORS(DefaultCORSConfig())(noopHandler)
	call := func(method, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/logs/access", nil)
		req.Header.Set("Origin", origin)
		if method == http.MethodOptions {
			req.Header.Set("Access-Control-Request-Method", "GET")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(http.MethodGet, "https://b.example"); rec.Header().Get("Access-Control-Allow-Origin") != "https://b.example" || rec.Header().Get("Vary") != "Origin" {
		t.Fatalf("listed origin: %v", rec.Header())
	}
	if rec := call(http.MethodOptions, "https://a.example"); rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status %d", rec.Code)
	}
	if rec := call(http.MethodGet, "https://c.example"); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unlisted origin allowed")
	}
	t.Setenv("CORS_ALLOW_ORIGIN", "*")
	h = CORS(DefaultCORSConfig())(noopHandler)
	if rec := call(http.MethodGet, "https://c.example"); rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("explicit * not honored")
	}
}

package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// The synthetic build in testdata/build stands in for dashboard/dist: an
// index.html made with a relative base, one hashed module, a favicon and
// the placeholder runtime-config.js that Vite copies from public/.
const (
	hashedAsset = "assets/app-3f2a9c1b.js"
	runtimeBody = "window.__DASHBOARD_CONFIG__ = {\"basePath\":\"\"};\n"
)

func newTestHandler(t *testing.T, base string) *Handler {
	t.Helper()
	h, err := New(Options{Files: os.DirFS("testdata/build"), BasePath: base, RuntimeConfig: []byte(runtimeBody)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !h.Installed() {
		t.Fatal("the test build was not found")
	}
	return h
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// bases runs a case at the root and under a subpath with the same build.
var bases = []struct{ name, base, prefix string }{
	{"root", "", "/"},
	{"subpath", "/logs", "/logs/"},
	{"other subpath", "/tld/v4", "/tld/v4/"},
}

func expectIndex(t *testing.T, rec *httptest.ResponseRecorder, prefix string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != CacheIndex {
		t.Errorf("Cache-Control %q, want %q", cc, CacheIndex)
	}
	body := rec.Body.String()
	if want := `<head><base href="` + prefix + `">`; !strings.Contains(body, want) {
		t.Errorf("index lacks %s:\n%s", want, body)
	}
	if !strings.Contains(body, `<div id="root">`) {
		t.Errorf("not the app shell:\n%s", body)
	}
}

func TestRootServesIndex(t *testing.T) {
	for _, b := range bases {
		t.Run(b.name, func(t *testing.T) {
			h := newTestHandler(t, b.base)
			expectIndex(t, get(t, h, b.prefix), b.prefix)
			expectIndex(t, get(t, h, b.prefix+"index.html"), b.prefix)
		})
	}
}

func TestDeepLinkReloadServesIndex(t *testing.T) {
	for _, b := range bases {
		t.Run(b.name, func(t *testing.T) {
			h := newTestHandler(t, b.base)
			for _, p := range []string{"settings/alerts", "settings/alerts/", "dashboard/demo?agent=a1"} {
				expectIndex(t, get(t, h, b.prefix+p), b.prefix)
			}
		})
	}
}

func TestSubpathDeepLinkReload(t *testing.T) {
	h := newTestHandler(t, "/logs")
	expectIndex(t, get(t, h, "/logs/settings/alerts"), "/logs/")
}

func TestHashedAssetImmutableCache(t *testing.T) {
	for _, b := range bases {
		t.Run(b.name, func(t *testing.T) {
			rec := get(t, newTestHandler(t, b.base), b.prefix+hashedAsset)
			if rec.Code != http.StatusOK || rec.Body.String() != "console.log(\"app\");\n" {
				t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != CacheAsset {
				t.Errorf("Cache-Control %q, want %q", cc, CacheAsset)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
				t.Errorf("Content-Type %q", ct)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Error("no nosniff header")
			}
		})
	}
}

func TestSubpathServesAssets(t *testing.T) {
	rec := get(t, newTestHandler(t, "/logs"), "/logs/"+hashedAsset)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != CacheAsset {
		t.Fatalf("status %d Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestIndexNoCache(t *testing.T) {
	h := newTestHandler(t, "")
	rec := get(t, h, "/settings")
	etag := rec.Header().Get("ETag")
	if rec.Header().Get("Cache-Control") != CacheIndex || etag == "" {
		t.Fatalf("Cache-Control %q ETag %q", rec.Header().Get("Cache-Control"), etag)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("If-None-Match", etag)
	again := httptest.NewRecorder()
	h.ServeHTTP(again, req)
	if again.Code != http.StatusNotModified {
		t.Errorf("revalidation status %d, want 304", again.Code)
	}
}

func TestMissingAssetIs404NotIndex(t *testing.T) {
	for _, b := range bases {
		t.Run(b.name, func(t *testing.T) {
			h := newTestHandler(t, b.base)
			for _, p := range []string{"assets/missing.js", "assets/", "assets", "missing.png", "robots.txt", "assets/deep/x"} {
				rec := get(t, h, b.prefix+p)
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s: status %d, want 404", p, rec.Code)
				}
				if strings.Contains(rec.Body.String(), "<html") {
					t.Errorf("%s: answered the app shell", p)
				}
			}
		})
	}
}

func TestRuntimeConfigNoStore(t *testing.T) {
	for _, b := range bases {
		t.Run(b.name, func(t *testing.T) {
			rec := get(t, newTestHandler(t, b.base), b.prefix+RuntimeConfigName)
			if rec.Code != http.StatusOK || rec.Body.String() != runtimeBody {
				t.Fatalf("status %d body %q; the server's settings, not the build's placeholder, must be served",
					rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != CacheRuntime {
				t.Errorf("Cache-Control %q, want %q", cc, CacheRuntime)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
				t.Errorf("Content-Type %q", ct)
			}
		})
	}
}

func TestOutsideSubpathIs404(t *testing.T) {
	h := newTestHandler(t, "/logs")
	for _, p := range []string{"/", "/index.html", "/" + hashedAsset, "/settings", "/logsx/", "/other/logs/"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("%s: status %d body %q, want a plain 404", p, rec.Code, rec.Body.String())
		}
	}
}

func TestSubpathRedirectsWithoutSlash(t *testing.T) {
	h := newTestHandler(t, "/logs")
	for target, want := range map[string]string{"/logs": "/logs/", "/logs?x=1": "/logs/?x=1"} {
		rec := get(t, h, target)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != want {
			t.Errorf("%s: status %d Location %q, want 301 %q", target, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}

func TestFaviconContentType(t *testing.T) {
	for _, b := range bases {
		t.Run(b.name, func(t *testing.T) {
			rec := get(t, newTestHandler(t, b.base), b.prefix+"favicon.ico")
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/x-icon" {
				t.Fatalf("status %d Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
			}
			if cc := rec.Header().Get("Cache-Control"); cc != CacheStatic {
				t.Errorf("Cache-Control %q, want %q", cc, CacheStatic)
			}
		})
	}
}

func TestTraversalAndDotfilesRefused(t *testing.T) {
	files := fstest.MapFS{
		"index.html":    {Data: []byte("<html><head></head><body></body></html>")},
		".env":          {Data: []byte("SECRET=1")},
		"assets/.cache": {Data: []byte("x")},
	}
	h, err := New(Options{Files: files, BasePath: "/logs"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/logs/.env", "/logs/assets/.cache", "/logs/../.env", "/logs/assets/../../.env"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = p
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "SECRET") || rec.Body.String() == "x" {
			t.Errorf("%s leaked a dotfile", p)
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestHandler(t, "").ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("status %d Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestNotInstalled(t *testing.T) {
	for _, files := range []fstest.MapFS{nil, {}} {
		var o Options
		if files != nil {
			o.Files = files
		}
		h, err := New(o)
		if err != nil {
			t.Fatal(err)
		}
		if h.Installed() || len(h.Warnings()) != 1 {
			t.Errorf("Installed %v warnings %q", h.Installed(), h.Warnings())
		}
		if rec := get(t, h, "/settings"); rec.Code != http.StatusNotFound {
			t.Errorf("status %d, want 404", rec.Code)
		}
	}
}

func TestPrepareIndex(t *testing.T) {
	cases := []struct {
		name, raw, base, want, err string
		warn                       bool
	}{
		{name: "root", raw: "<html><head><title>x</title>", want: `<head><base href="/"><title>`},
		{name: "subpath", raw: "<html><HEAD lang=en>", base: "/logs", want: `<HEAD lang=en><base href="/logs/">`},
		{name: "escaped", raw: "<head>", base: `/a"b`, want: `<base href="/a&#34;b/">`},
		{name: "no head", raw: "<html><body>", err: "no <head>"},
		{name: "has base", raw: `<head><base href="/x/">`, err: "already has a <base>"},
		{name: "absolute build under subpath", raw: `<head><script src="/assets/a.js">`, base: "/logs", want: `<base href="/logs/">`, warn: true},
		{name: "absolute build at root", raw: `<head><script src="/assets/a.js">`, want: `<base href="/">`},
		{name: "protocol-relative is not root", raw: `<head><link href="//cdn.example/x.css">`, base: "/logs", want: `<base href="/logs/">`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, warnings, err := prepareIndex([]byte(c.raw), c.base)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("got %s, want it to contain %s", out, c.want)
			}
			if (len(warnings) > 0) != c.warn {
				t.Errorf("warnings %q, want some: %v", warnings, c.warn)
			}
		})
	}
}

func TestRuntimeConfigScriptEscapes(t *testing.T) {
	b, err := RuntimeConfigScript(map[string]string{"x": "</script><script>alert(1)</script>\u2028"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "</script>") || strings.Contains(s, "\u2028") {
		t.Errorf("unescaped: %s", s)
	}
	if !strings.HasPrefix(s, "window.__DASHBOARD_CONFIG__ = {") || !strings.HasSuffix(s, "};\n") {
		t.Errorf("shape: %s", s)
	}
}

func TestContentTypes(t *testing.T) {
	for name, want := range map[string]string{
		"a.CSS": "text/css; charset=utf-8", "a.svg": "image/svg+xml", "a.woff2": "font/woff2",
		"a.mjs": "text/javascript; charset=utf-8", "a.bin": "application/octet-stream", "noext": "application/octet-stream",
	} {
		if got := contentType(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

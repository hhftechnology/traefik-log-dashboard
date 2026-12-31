// Package web serves the production build of the web app (dashboard/dist)
// under the root or under the base path set in DASHBOARD_BASE_PATH.
//
// One build serves any base path: the app is built with a relative base
// (vite.config.ts), and index.html gets a <base href> naming the configured
// path when the server starts (index.go). Asset URLs in the HTML resolve
// against that element, and the modules, dynamic imports, workers and
// stylesheets resolve against their own URLs, so deep links reload under
// any prefix without rebuilding.
//
// Caching keeps the runtime settings out of anything cached:
//   - index.html: no-cache, with an ETag, so a new build shows on the next load
//   - assets/: public, max-age one year, immutable; file names carry a hash
//   - other files, such as favicon.ico: public, max-age five minutes
//   - runtime-config.js: no-store, generated from the server's settings
//
// Paths with a file extension, and anything under assets/, that name no
// file answer 404, never the app shell. Every other path under the base is
// a route of the app and answers index.html. The handler never lists a
// directory and never serves a dotfile.
package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// Cache-Control values. Exported so tests and the image check (T07.4) name
// the same policy.
const (
	CacheIndex   = "no-cache"
	CacheAsset   = "public, max-age=31536000, immutable"
	CacheStatic  = "public, max-age=300"
	CacheRuntime = "no-store"
	CacheMissing = "no-cache"
)

// RuntimeConfigName is the script that sets window.__DASHBOARD_CONFIG__.
const RuntimeConfigName = "runtime-config.js"

// assetsDir holds the hashed build output.
const assetsDir = "assets"

// Options are what New needs.
type Options struct {
	// Files is the build output, with index.html at its top. Nil, or a
	// tree without index.html, serves no app: every page answers 404 and
	// Installed reports false.
	Files fs.FS
	// BasePath is "" for the root or a path such as "/logs", without a
	// trailing slash, as config.UISettings holds it.
	BasePath string
	// RuntimeConfig is the body of runtime-config.js.
	RuntimeConfig []byte
	// MapSources are the CSP sources the page may load its map from; see
	// MapSources. Nil allows none.
	MapSources []string
}

// Handler serves the web app. Build it with New.
type Handler struct {
	files     fs.FS
	base      string // "" or "/logs"
	index     []byte
	indexETag string
	runtime   []byte
	csp       string
	warnings  []string
}

// New reads index.html once and prepares it for the base path. A missing
// index.html is not an error, so the API runs without the app; an
// index.html that cannot take a <base> element is.
func New(o Options) (*Handler, error) {
	h := &Handler{
		files:   o.Files,
		base:    strings.TrimRight(o.BasePath, "/"),
		runtime: bytes.Clone(o.RuntimeConfig),
		csp:     contentSecurityPolicy(o.MapSources),
	}
	if h.files == nil {
		h.warnings = append(h.warnings, "no web app directory is set, so only the API is served")
		return h, nil
	}
	raw, err := fs.ReadFile(h.files, "index.html")
	if errors.Is(err, fs.ErrNotExist) {
		h.warnings = append(h.warnings, "the web app directory has no index.html, so only the API is served")
		return h, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read index.html: %w", err)
	}
	index, warnings, err := prepareIndex(raw, h.base)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(index)
	h.index = index
	h.indexETag = `"` + hex.EncodeToString(sum[:8]) + `"`
	h.warnings = append(h.warnings, warnings...)
	return h, nil
}

// Installed reports whether an app build was found.
func (h *Handler) Installed() bool { return h.index != nil }

// Warnings lists problems found at start that do not stop the server.
func (h *Handler) Warnings() []string { return append([]string(nil), h.warnings...) }

// ServeHTTP answers GET and HEAD for paths under the base path.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	p := r.URL.Path
	if h.base != "" && p == h.base {
		target := h.base + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	rel, ok := strings.CutPrefix(p, h.base+"/")
	if !ok {
		notFound(w)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		plain(w, http.StatusMethodNotAllowed, CacheMissing, "Method not allowed.")
		return
	}
	switch rel {
	case RuntimeConfigName:
		h.serveRuntimeConfig(w, r)
		return
	case "", "index.html":
		h.serveIndex(w, r)
		return
	}
	name, ok := cleanName(rel)
	if !ok {
		notFound(w)
		return
	}
	if h.serveFile(w, r, name) {
		return
	}
	if isFilePath(name) {
		notFound(w)
		return
	}
	h.serveIndex(w, r) // a route of the app: deep links reload
}

func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	if h.index == nil {
		plain(w, http.StatusNotFound, CacheMissing, "The web app is not installed on this server.")
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", CacheIndex)
	hd.Set("ETag", h.indexETag)
	hd.Set("Content-Security-Policy", h.csp)
	hd.Set("X-Frame-Options", "SAMEORIGIN") // frame-ancestors, for older browsers
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(h.index))
}

func (h *Handler) serveRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	hd := w.Header()
	hd.Set("Content-Type", contentType(RuntimeConfigName))
	hd.Set("Cache-Control", CacheRuntime)
	http.ServeContent(w, r, RuntimeConfigName, time.Time{}, bytes.NewReader(h.runtime))
}

// serveFile serves name when it is a regular file of the build and reports
// whether it did.
func (h *Handler) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if h.files == nil {
		return false
	}
	f, err := h.files.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		content = bytes.NewReader(b)
	}
	hd := w.Header()
	hd.Set("Content-Type", contentType(name))
	if inAssets(name) {
		hd.Set("Cache-Control", CacheAsset)
	} else {
		hd.Set("Cache-Control", CacheStatic)
	}
	http.ServeContent(w, r, name, info.ModTime(), content)
	return true
}

// cleanName turns the path after the base into a name inside the build. It
// refuses anything that would leave the tree or reach a dotfile.
func cleanName(rel string) (string, bool) {
	name := path.Clean(strings.TrimSuffix(rel, "/"))
	if !fs.ValidPath(name) || name == "." {
		return "", false
	}
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return "", false
		}
	}
	return name, true
}

func inAssets(name string) bool {
	return name == assetsDir || strings.HasPrefix(name, assetsDir+"/")
}

// isFilePath reports whether a missing path names a file rather than a
// route: anything under assets/, or a last segment with an extension.
func isFilePath(name string) bool {
	return inAssets(name) || path.Ext(name) != ""
}

func notFound(w http.ResponseWriter) {
	plain(w, http.StatusNotFound, CacheMissing, "Not found.")
}

func plain(w http.ResponseWriter, status int, cache, msg string) {
	hd := w.Header()
	hd.Set("Content-Type", "text/plain; charset=utf-8")
	hd.Set("Cache-Control", cache)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg+"\n")
}

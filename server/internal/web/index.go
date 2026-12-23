package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"path"
	"regexp"
	"strings"
)

var (
	headTag = regexp.MustCompile(`(?i)<head(\s[^>]*)?>`)
	baseTag = regexp.MustCompile(`(?i)<base[\s>/]`)
	// rootURL finds src or href values that start at the site root, such
	// as "/assets/app.js", which a <base> element does not move.
	rootURL = regexp.MustCompile(`(?i)\s(?:src|href)\s*=\s*["']?/[^/]`)
)

// prepareIndex puts a <base href> for the base path first in <head>, so
// every relative URL in the page resolves under the base path whatever the
// path of the page that loaded it. It runs once, at start.
//
// The base path comes from the server's configuration, never from a
// request, and is escaped for an attribute value all the same.
func prepareIndex(raw []byte, base string) (index []byte, warnings []string, err error) {
	loc := headTag.FindIndex(raw)
	if loc == nil {
		return nil, nil, errors.New("index.html has no <head> element to put the base path in")
	}
	if baseTag.Match(raw) {
		return nil, nil, errors.New("index.html already has a <base> element; build the web app without one")
	}
	elem := `<base href="` + html.EscapeString(base+"/") + `">`
	out := make([]byte, 0, len(raw)+len(elem))
	out = append(out, raw[:loc[1]]...)
	out = append(out, elem...)
	out = append(out, raw[loc[1]:]...)
	if base != "" && rootURL.Match(raw) {
		warnings = append(warnings, fmt.Sprintf(
			"index.html loads files from the site root, so they will not load under the base path %s; "+
				"build the web app with its default relative base (pnpm run build:client)", base))
	}
	return out, warnings, nil
}

// RuntimeConfigScript renders runtime-config.js: one statement that sets
// window.__DASHBOARD_CONFIG__ to settings encoded as JSON. encoding/json
// escapes <, > and &, and U+2028 and U+2029, so the value cannot end the
// script or the statement early.
func RuntimeConfigScript(settings any) ([]byte, error) {
	b, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("encode runtime settings: %w", err)
	}
	var out bytes.Buffer
	out.WriteString("window.__DASHBOARD_CONFIG__ = ")
	out.Write(b)
	out.WriteString(";\n")
	return out.Bytes(), nil
}

// contentTypes is the server's own table, so a file's type does not depend
// on the MIME files of the image it runs in.
var contentTypes = map[string]string{
	".avif":        "image/avif",
	".css":         "text/css; charset=utf-8",
	".gif":         "image/gif",
	".html":        "text/html; charset=utf-8",
	".ico":         "image/x-icon",
	".jpeg":        "image/jpeg",
	".jpg":         "image/jpeg",
	".js":          "text/javascript; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".mjs":         "text/javascript; charset=utf-8",
	".png":         "image/png",
	".svg":         "image/svg+xml",
	".ttf":         "font/ttf",
	".txt":         "text/plain; charset=utf-8",
	".wasm":        "application/wasm",
	".webmanifest": "application/manifest+json",
	".webp":        "image/webp",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
}

func contentType(name string) string {
	if ct, ok := contentTypes[strings.ToLower(path.Ext(name))]; ok {
		return ct
	}
	return "application/octet-stream"
}

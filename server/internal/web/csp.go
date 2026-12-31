package web

import "strings"

// contentSecurityPolicy is the policy sent with index.html. Scripts come
// from this server only, and no other site may frame the app. Inline styles
// stay allowed because the UI and the map set style attributes. mapSources
// are the outside hosts the map reads its style, tiles, fonts and sprites
// from. MapLibre draws images it fetched from blob: URLs.
func contentSecurityPolicy(mapSources []string) string {
	outside := ""
	if len(mapSources) > 0 {
		outside = " " + strings.Join(mapSources, " ")
	}
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:" + outside,
		"font-src 'self' data:",
		"connect-src 'self'" + outside,
		"worker-src 'self' blob:",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'self'",
	}, "; ")
}

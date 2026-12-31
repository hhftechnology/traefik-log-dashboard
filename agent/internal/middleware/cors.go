package middleware

import (
	"net/http"
	"os"
	"slices"
	"strings"
)

// CORSConfig holds CORS configuration options. With no origin listed the
// middleware sends no CORS header at all: the v4 dashboard calls agents
// from its server, so browsers never need cross-origin access.
type CORSConfig struct {
	// AllowOrigins are the origins a browser may call from, compared
	// exactly. "*" allows any origin and must be listed on purpose.
	AllowOrigins []string
	AllowMethods string
	AllowHeaders string
}

// DefaultCORSConfig reads CORS_ALLOW_ORIGIN, a comma-separated list of
// origins. Unlike v3, an unset or empty variable allows no origin instead
// of every one.
func DefaultCORSConfig() CORSConfig {
	var origins []string
	for o := range strings.SplitSeq(os.Getenv("CORS_ALLOW_ORIGIN"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, strings.TrimSuffix(o, "/"))
		}
	}
	return CORSConfig{
		AllowOrigins: origins,
		AllowMethods: "GET, POST, OPTIONS",
		AllowHeaders: "Content-Type, Authorization, X-Agent-Token, Last-Event-ID",
	}
}

// allowed returns the Access-Control-Allow-Origin value for origin, or ""
// when the origin is not listed.
func (c CORSConfig) allowed(origin string) string {
	switch {
	case origin == "" || len(c.AllowOrigins) == 0:
		return ""
	case slices.Contains(c.AllowOrigins, "*"):
		return "*"
	case slices.Contains(c.AllowOrigins, origin):
		return origin
	}
	return ""
}

// CORS returns a middleware that sends CORS headers to listed origins and
// answers their preflight requests. Other requests pass unchanged.
func CORS(config CORSConfig) Middleware {
	return func(next http.Handler) http.Handler {
		if len(config.AllowOrigins) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Origin")
			allow := config.allowed(r.Header.Get("Origin"))
			if allow == "" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", allow)
			w.Header().Set("Access-Control-Allow-Methods", config.AllowMethods)
			w.Header().Set("Access-Control-Allow-Headers", config.AllowHeaders)
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

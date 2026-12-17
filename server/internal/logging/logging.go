// Package logging builds the server's structured logger: JSON lines through
// log/slog, with the values of credential-like attributes replaced, so a
// token, cookie or Authorization header never reaches the log even when a
// caller passes one by mistake.
package logging

import (
	"io"
	"log/slog"
	"strings"
)

// Redacted replaces the value of every attribute whose key looks like a
// credential.
const Redacted = "[redacted]"

// sensitive are key fragments, compared without case, that mark an attribute
// as a credential.
var sensitive = []string{"authorization", "cookie", "token", "password", "passwd", "secret", "apikey", "api_key", "credential"}

// IsSensitiveKey reports whether an attribute or header with this name holds
// a credential.
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	for _, s := range sensitive {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// New returns a JSON logger writing to w at level and above.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() != slog.KindGroup && IsSensitiveKey(a.Key) {
				return slog.String(a.Key, Redacted)
			}
			return a
		},
	}))
}

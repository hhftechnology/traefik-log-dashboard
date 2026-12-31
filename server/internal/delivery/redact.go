package delivery

import (
	"errors"
	"regexp"
	"strings"
)

// maxErrorLen bounds a stored error.
const maxErrorLen = 256

var (
	urlPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	// Long runs of token characters, such as a webhook secret or a bot
	// token ("123456:ABC..."), or a host and path left without a scheme.
	tokenPattern = regexp.MustCompile(`[A-Za-z0-9_\-:.%/=+]{24,}`)
)

// Redact returns err's text without URLs, token-like strings or any of
// secrets (the destination URL and its parts), cut to a bounded length.
// Attempts and logs only ever keep redacted errors.
func Redact(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	for _, sec := range secrets {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	s = urlPattern.ReplaceAllString(s, "[url]")
	s = tokenPattern.ReplaceAllString(s, "[redacted]")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxErrorLen {
		s = s[:maxErrorLen]
	}
	return s
}

// secretsOf is the destination URL and its query and path, which a
// transport error may quote.
func secretsOf(url string) []string {
	out := []string{url}
	if i := strings.Index(url, "://"); i >= 0 {
		rest := url[i+3:]
		out = append(out, rest)
		if j := strings.IndexAny(rest, "/?"); j >= 0 {
			out = append(out, rest[j:])
		}
	}
	return out
}

var errNoSender = errors.New("no sender for this destination type")

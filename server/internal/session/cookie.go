package session

import (
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Cookie names. The __Host- prefix makes the browser refuse the cookie
// unless it is Secure, has Path=/ and no Domain, so another site on the
// same domain can't set or shadow it. It is only possible over HTTPS at
// the root; under a base path, or over plain HTTP, the plain name is used.
const (
	CookieName     = "tld_session"
	HostCookieName = "__Host-tld_session"
)

// Secure says when the cookie gets the Secure attribute.
type Secure int

const (
	// SecureAuto sets it when the request came over HTTPS: on a TLS
	// connection, or through a proxy that sent X-Forwarded-Proto: https.
	SecureAuto Secure = iota
	// SecureAlways always sets it.
	SecureAlways
	// SecureNever never sets it, for plain-HTTP test installs.
	SecureNever
)

// CookieOptions say how the session cookie is written.
type CookieOptions struct {
	// BasePath is where the dashboard is served, such as /logs; "" is the
	// root. It is the cookie's Path.
	BasePath string
	Secure   Secure
}

// overHTTPS reports whether the cookie should be Secure for r. The
// forwarded header only ever adds the attribute; a client that forges it
// over plain HTTP gets a cookie its own browser won't send back.
func (c CookieOptions) overHTTPS(r *http.Request) bool {
	switch c.Secure {
	case SecureAlways:
		return true
	case SecureNever:
		return false
	}
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (c CookieOptions) name(secure bool) string {
	if secure && c.BasePath == "" {
		return HostCookieName
	}
	return CookieName
}

func (c CookieOptions) path() string {
	if c.BasePath == "" {
		return "/"
	}
	return c.BasePath
}

// secret reads the session secret, preferring the __Host- cookie.
func (c CookieOptions) secret(r *http.Request) (string, bool) {
	for _, name := range []string{HostCookieName, CookieName} {
		if ck, err := r.Cookie(name); err == nil && ck.Value != "" {
			return ck.Value, true
		}
	}
	return "", false
}

// SetCookie writes the session cookie: HttpOnly, SameSite=Lax, Path at
// the base path, Secure over HTTPS, kept by the browser until the
// session's absolute expiry.
func (m *Manager) SetCookie(w http.ResponseWriter, r *http.Request, secret string, s store.Session) {
	secure := m.cookies.overHTTPS(r)
	maxAge := int(s.AbsoluteExpiresAt.Sub(m.now()) / time.Second)
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookies.name(secure),
		Value:    secret,
		Path:     m.cookies.path(),
		MaxAge:   max(maxAge, 1),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearCookie expires the session cookie this request would use.
func (m *Manager) ClearCookie(w http.ResponseWriter, r *http.Request) {
	secure := m.cookies.overHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookies.name(secure),
		Value:    "",
		Path:     m.cookies.path(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// Sign-in challenge cookies hold the secret of a sign-in that waits for
// its second step. They are SameSite=Strict and live only as long as the
// challenge.
const (
	ChallengeCookieName     = "tld_signin"
	HostChallengeCookieName = "__Host-tld_signin"
)

func (c CookieOptions) challengeName(secure bool) string {
	if secure && c.BasePath == "" {
		return HostChallengeCookieName
	}
	return ChallengeCookieName
}

// SetChallengeCookie writes the sign-in challenge cookie, kept for maxAge.
func (m *Manager) SetChallengeCookie(w http.ResponseWriter, r *http.Request, secret string, maxAge time.Duration) {
	secure := m.cookies.overHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookies.challengeName(secure),
		Value:    secret,
		Path:     m.cookies.path(),
		MaxAge:   max(int(maxAge/time.Second), 1),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

// ChallengeSecret reads the sign-in challenge cookie, preferring the
// __Host- one.
func (m *Manager) ChallengeSecret(r *http.Request) (string, bool) {
	for _, name := range []string{HostChallengeCookieName, ChallengeCookieName} {
		if ck, err := r.Cookie(name); err == nil && ck.Value != "" {
			return ck.Value, true
		}
	}
	return "", false
}

// ClearChallengeCookie expires the sign-in challenge cookie.
func (m *Manager) ClearChallengeCookie(w http.ResponseWriter, r *http.Request) {
	secure := m.cookies.overHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookies.challengeName(secure),
		Value:    "",
		Path:     m.cookies.path(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

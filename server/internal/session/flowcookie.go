package session

import "net/http"

// Sign-in flow cookie names. The cookie ties an OpenID Connect sign-in to
// the browser that started it, so a callback link from someone else's
// sign-in can't sign this browser in.
const (
	FlowCookieName     = "tld_oidc"
	HostFlowCookieName = "__Host-tld_oidc"
)

// SetFlowCookie writes the short-lived sign-in flow cookie with the same
// attributes as the session cookie: HttpOnly, SameSite=Lax (sent on the
// provider's top-level redirect back), Path at the base path and Secure
// over HTTPS.
func (m *Manager) SetFlowCookie(w http.ResponseWriter, r *http.Request, value string, maxAgeSeconds int) {
	secure := m.cookies.overHTTPS(r)
	name := FlowCookieName
	if secure && m.cookies.BasePath == "" {
		name = HostFlowCookieName
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: m.cookies.path(), MaxAge: maxAgeSeconds,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	})
}

// FlowCookie reads the sign-in flow cookie, preferring the __Host- one.
func (m *Manager) FlowCookie(r *http.Request) string {
	for _, name := range []string{HostFlowCookieName, FlowCookieName} {
		if ck, err := r.Cookie(name); err == nil && ck.Value != "" {
			return ck.Value
		}
	}
	return ""
}

// ClearFlowCookie expires the sign-in flow cookie.
func (m *Manager) ClearFlowCookie(w http.ResponseWriter, r *http.Request) {
	m.SetFlowCookie(w, r, "", -1)
}

// NewSecret returns 256 random bits as 43 base64url characters, the form
// of a session secret, for other single-use credentials.
func NewSecret() string { return newSecret() }

package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
)

// from sends a request as if it came from peer, with X-Forwarded-For
// entries when given.
func (x *site) from(t *testing.T, peer, method, path string, body any, h map[string]string, xff ...string) (code int, out []byte, cookies []*http.Cookie) {
	t.Helper()
	req := request(t, method, path, body, nil)
	req.RemoteAddr = peer
	for k, v := range h {
		req.Header.Set(k, v)
	}
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	w := x.serve(req)
	return w.Code, w.Body.Bytes(), w.Result().Cookies()
}

// TestSignInLimitPerClientBehindTrustedProxy: T09.2 keyed the sign-in limit
// on the peer, so behind a proxy every caller shared one bucket. With the
// proxy trusted, each forwarded client network gets its own; a peer that is
// not trusted can't pick a bucket by forging X-Forwarded-For.
func TestSignInLimitPerClientBehindTrustedProxy(t *testing.T) {
	x := newSite(t, siteOptions{limit: identity.Limit{Burst: 2, Every: time.Hour}, trusted: "10.0.0.0/8"})
	attempt := func(peer string, n int, xff ...string) int {
		code, _, _ := x.from(t, peer, http.MethodPost, "/api/v1/sessions",
			map[string]string{"username": fmt.Sprintf("synthetic-nobody-%d", n), "password": "synthetic-password-9999"}, nil, xff...)
		return code
	}
	n := 0
	try := func(peer string, xff ...string) int { n++; return attempt(peer, n, xff...) }

	// Client A, behind the trusted proxy, uses up its own limit.
	for range 2 {
		if c := try("10.0.0.2:4000", "198.51.100.7"); c != http.StatusUnauthorized {
			t.Fatalf("client A = %d, want 401", c)
		}
	}
	if c := try("10.0.0.2:4000", "198.51.100.8"); c != http.StatusTooManyRequests {
		t.Fatalf("client A's network, third attempt = %d, want 429 (/24 bucket)", c)
	}
	// Client B, another network through the same proxy, is not affected.
	if c := try("10.0.0.2:4000", "203.0.113.9"); c != http.StatusUnauthorized {
		t.Fatalf("client B behind the same proxy = %d, want 401: it shares A's bucket", c)
	}
	// A client-written entry to the left is ignored: still client A.
	if c := try("10.0.0.2:4000", "192.0.2.1, 198.51.100.7"); c != http.StatusTooManyRequests {
		t.Fatalf("forged left entry = %d, want 429", c)
	}
	// An untrusted peer forging X-Forwarded-For stays in its own bucket.
	for i := range 2 {
		if c := try("192.0.2.200:5000", fmt.Sprintf("198.18.%d.1", i)); c != http.StatusUnauthorized {
			t.Fatalf("untrusted peer attempt %d = %d", i, c)
		}
	}
	if c := try("192.0.2.200:5000", "198.18.9.1"); c != http.StatusTooManyRequests {
		t.Fatalf("untrusted peer forging X-Forwarded-For = %d, want 429", c)
	}
}

// TestSessionRecordsForwardedClient: the network kept with a session is
// the forwarded client's when the proxy is trusted, the peer's otherwise.
func TestSessionRecordsForwardedClient(t *testing.T) {
	x := newSite(t, siteOptions{trusted: "10.0.0.0/8"})
	prefix := func(peer string, xff ...string) string {
		t.Helper()
		code, body, cookies := x.from(t, peer, http.MethodPost, "/api/v1/sessions",
			map[string]string{"username": adminName, "password": adminPassword}, nil, xff...)
		if code != http.StatusCreated {
			t.Fatalf("sign-in = %d %s", code, body)
		}
		w := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, cookies)
		var s gen.Session
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		v, _ := s.IpPrefix.Get()
		return v
	}
	if got := prefix("10.0.0.2:1", "198.51.100.7"); got != "198.51.100.0/24" {
		t.Errorf("behind the trusted proxy: %q, want the client's network", got)
	}
	if got := prefix("192.0.2.200:1", "198.51.100.7"); got != "192.0.2.0/24" {
		t.Errorf("untrusted peer: %q, want the peer's network", got)
	}
}

// TestForwardedUserIgnoredFromUntrustedPeer: DASHBOARD_FORWARDED_USER_HEADER
// counts only from a trusted proxy, only for an enabled local user, and
// never over a token or a session.
func TestForwardedUserIgnoredFromUntrustedPeer(t *testing.T) {
	x := newSite(t, siteOptions{trusted: "10.0.0.0/8", forwardedUser: "Remote-User"})
	admin := x.signIn(t, adminName, adminPassword)
	viewer := x.createUser(t, admin, userName, userPassword)
	as := func(peer, user string) int {
		code, _, _ := x.from(t, peer, http.MethodGet, "/api/v1/users", nil, map[string]string{"Remote-User": user})
		return code
	}
	if c := as("10.0.0.2:1", adminName); c != http.StatusOK {
		t.Fatalf("trusted proxy naming the admin = %d, want 200", c)
	}
	if c := as("203.0.113.1:1", adminName); c != http.StatusUnauthorized {
		t.Fatalf("untrusted peer naming the admin = %d, want 401", c)
	}
	if c := as("10.0.0.2:1", "synthetic-nobody"); c != http.StatusUnauthorized {
		t.Fatalf("unknown forwarded user = %d, want 401 (no account is created)", c)
	}
	// The viewer's role applies, not the proxy's say.
	if c := as("10.0.0.2:1", userName); c != http.StatusForbidden {
		t.Fatalf("forwarded viewer on users:read = %d, want 403", c)
	}
	// A disabled user is refused.
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+viewer.Id, map[string]any{"disabled": true}, admin); w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
	if c, _, _ := x.from(t, "10.0.0.2:1", http.MethodGet, "/api/v1/roles", nil, map[string]string{"Remote-User": userName}); c != http.StatusUnauthorized {
		t.Fatalf("forwarded disabled user = %d, want 401", c)
	}
	// A bad token is never rescued by a forwarded name.
	if c, _, _ := x.from(t, "10.0.0.2:1", http.MethodGet, "/api/v1/users", nil, map[string]string{"Remote-User": adminName, "X-TLD-Token": "tld_0000000000000000_bad"}); c != http.StatusUnauthorized {
		t.Fatalf("bad token with a forwarded admin = %d, want 401", c)
	}
	// Session-only operations stay closed to a forwarded user.
	if c, _, _ := x.from(t, "10.0.0.2:1", http.MethodGet, "/api/v1/me/tokens", nil, map[string]string{"Remote-User": adminName}); c == http.StatusOK {
		t.Fatal("forwarded user listed API tokens")
	}
	// Without the setting, the header means nothing, even from a trusted peer.
	plain := newSite(t, siteOptions{trusted: "10.0.0.0/8"})
	if c, _, _ := plain.from(t, "10.0.0.2:1", http.MethodGet, "/api/v1/users", nil, map[string]string{"Remote-User": adminName}); c != http.StatusUnauthorized {
		t.Fatalf("header with the setting off = %d, want 401", c)
	}
}

// TestProxyCredentialsNeverLogged sends proxy credentials in every form a
// proxy may pass on: Basic Auth, Pangolin's headers and p_token query, a
// proxy cookie. None is an identity and none reaches the log.
func TestProxyCredentialsNeverLogged(t *testing.T) {
	x := newSite(t, siteOptions{trusted: "10.0.0.0/8", forwardedUser: "Remote-User"})
	secrets := []string{"synthetic-basic-pass-77", "tokentokentoken77", "idididid77", "synthetic-proxy-cookie-77"}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("synthetic-proxy-user:synthetic-basic-pass-77"))
	h := map[string]string{
		"Authorization":     basic,
		"P-Access-Token-Id": "idididid77",
		"P-Access-Token":    "tokentokentoken77",
		"Cookie":            "pangolin_session=synthetic-proxy-cookie-77",
	}
	for _, peer := range []string{"10.0.0.2:1", "203.0.113.1:1"} {
		code, _, _ := x.from(t, peer, http.MethodGet, "/api/v1/users?p_token=idididid77.tokentokentoken77", nil, h, "198.51.100.7")
		if code != http.StatusUnauthorized {
			t.Fatalf("proxy credentials alone from %s = %d, want 401", peer, code)
		}
	}
	// With a forwarded user the request succeeds; the credentials still
	// stay out of the log.
	h["Remote-User"] = adminName
	if code, body, _ := x.from(t, "10.0.0.2:1", http.MethodGet, "/api/v1/users?p_token=idididid77.tokentokentoken77", nil, h); code != http.StatusOK {
		t.Fatalf("forwarded admin = %d %s", code, body)
	}
	logs := x.logs.String()
	if !strings.Contains(logs, `"path":"/api/v1/users"`) {
		t.Fatalf("no request record:\n%s", logs)
	}
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("the log holds %q", s)
		}
	}
}

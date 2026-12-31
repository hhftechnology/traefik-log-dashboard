package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

const (
	secondAdmin    = "synthetic-admin-2"
	secondPassword = "synthetic-password-0005"
)

// createUserRole has the administrator create a user with a role.
func (x *site) createUserRole(t *testing.T, admin []*http.Cookie, username, password, role string) gen.User {
	t.Helper()
	w := x.do(t, http.MethodPost, "/api/v1/users", map[string]any{"username": username, "role": role, "password": password}, admin)
	if w.Code != http.StatusCreated {
		t.Fatalf("create user = %d %s", w.Code, w.Body)
	}
	var u gen.User
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

// newToken is a created token with its text as a plain string.
type newToken struct {
	gen.ApiTokenCreated
	Token string
}

// createToken creates an API token for the signed-in caller.
func (x *site) createToken(t *testing.T, cookies []*http.Cookie, body map[string]any) newToken {
	t.Helper()
	w := x.do(t, http.MethodPost, "/api/v1/me/tokens", body, cookies)
	if w.Code != http.StatusCreated {
		t.Fatalf("create token = %d %s", w.Code, w.Body)
	}
	var out gen.ApiTokenCreated
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Token == nil {
		t.Fatalf("created token body %s: %v", w.Body, err)
	}
	return newToken{ApiTokenCreated: out, Token: *out.Token}
}

// withToken sends a request with the token in the given header.
func (x *site) withToken(t *testing.T, method, path, header, value string, body any) *httptest.ResponseRecorder {
	t.Helper()
	req := request(t, method, path, body, nil)
	req.Header.Set(header, value)
	return x.serve(req)
}

func bearer(tok string) string { return "Bearer " + tok }

func TestTokenShownOnce(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	created := x.createToken(t, admin, map[string]any{"name": "synthetic-ci", "scopes": []string{"users:read"}})
	if !strings.HasPrefix(created.Token, "tld_"+created.Id+"_") || len(created.Token) != 64 {
		t.Fatalf("token = %d characters, id %s", len(created.Token), created.Id)
	}
	_, secret, _ := strings.Cut(created.Token[4:], "_")
	w := x.do(t, http.MethodGet, "/api/v1/me/tokens", nil, admin)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), `"token"`) {
		t.Fatalf("list = %d %s: it must not show the secret again", w.Code, w.Body)
	}
	var list gen.ApiTokenList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Items) != 1 || list.Items[0].Id != created.Id {
		t.Fatalf("list = %s", w.Body)
	}
	if got := x.createToken(t, admin, map[string]any{"name": "synthetic-ci", "scopes": []string{"users:read"}}); got.Token == created.Token {
		t.Fatal("two tokens share a text")
	}
}

func TestTokenStoredHashed(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	created := x.createToken(t, admin, map[string]any{"name": "synthetic-ci", "scopes": []string{"users:read"}})
	_, secret, _ := strings.Cut(created.Token[4:], "_")
	var row, hash string
	err := rawDB(t, x).QueryRow(`SELECT id || user_id || name || secret_hash || scopes || COALESCE(agent_ids, ''),
		secret_hash FROM api_tokens WHERE id = ?`, created.Id).Scan(&row, &hash)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, secret) || strings.Contains(row, created.Token) {
		t.Fatal("the stored row holds the token secret")
	}
	sum := sha256.Sum256([]byte(secret))
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatal("the token is not stored by the SHA-256 of its secret")
	}
	if raw, err := base64.RawURLEncoding.DecodeString(secret); err != nil || len(raw) != 32 {
		t.Fatalf("secret is not 32 random bytes: %v", err)
	}
}

func TestTokenExpiryEnforced(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	x := newSite(t, siteOptions{clock: c})
	admin := x.signIn(t, adminName, adminPassword)
	for _, days := range []int{0, 366} {
		if w := x.do(t, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "n", "scopes": []string{"users:read"},
			"expiresInDays": days}, admin); w.Code != http.StatusBadRequest {
			t.Fatalf("expiresInDays %d = %d %s, want 400", days, w.Code, w.Body)
		}
	}
	def := x.createToken(t, admin, map[string]any{"name": "default", "scopes": []string{"users:read"}})
	exp, _ := time.Parse(time.RFC3339, def.ExpiresAt.String())
	created, _ := time.Parse(time.RFC3339, def.CreatedAt.String())
	if got := exp.Sub(created); got != 90*24*time.Hour {
		t.Fatalf("default lifetime = %v, want 90 days", got)
	}
	short := x.createToken(t, admin, map[string]any{"name": "short", "scopes": []string{"users:read"}, "expiresInDays": 1})
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "Authorization", bearer(short.Token), nil); w.Code != http.StatusOK {
		t.Fatalf("fresh token = %d %s", w.Code, w.Body)
	}
	c.add(24*time.Hour + time.Second)
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "Authorization", bearer(short.Token), nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired token = %d %s, want 401", w.Code, w.Body)
	}
}

// TestTokenRefusesValuesThatAreNoAgentID checks the answer for an agentIds
// entry that breaks the contract's Id pattern: 422 naming the field.
func TestTokenRefusesValuesThatAreNoAgentID(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	for _, id := range []string{"", " ", "-a", "a b", "a\x00", "a\n", "é", strings.Repeat("a", 65)} {
		w := x.do(t, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "n", "scopes": []string{"users:read"}, "agentIds": []string{"a1", id}}, admin)
		if w.Code != http.StatusUnprocessableEntity || (*errorBody(t, w).Details)["field"] != "agentIds" {
			t.Errorf("agent ID %q = %d %s, want 422", id, w.Code, w.Body)
		}
	}
	x.expect(t, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "n", "scopes": []string{"users:read"}, "agentIds": []string{"a1", "a1", strings.Repeat("a", 64)}}, admin, http.StatusCreated)
}

// TestTokenNeverExceedsOwner: a token holds only scopes its owner holds,
// and loses a scope on the next request after the owner does.
func TestTokenNeverExceedsOwner(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	w := x.do(t, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "n", "scopes": []string{"users:read"}}, viewer)
	if w.Code != http.StatusUnprocessableEntity || (*errorBody(t, w).Details)["field"] != "scopes" {
		t.Fatalf("viewer asking for users:read = %d %s, want 422", w.Code, w.Body)
	}

	second := x.createUserRole(t, admin, secondAdmin, secondPassword, "admin")
	tok := x.createToken(t, x.signIn(t, secondAdmin, secondPassword), map[string]any{"name": "n", "scopes": []string{"users:read"}})
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusOK {
		t.Fatalf("admin token = %d %s", w.Code, w.Body)
	}
	if w := x.withToken(t, http.MethodPost, "/api/v1/users", "X-TLD-Token", tok.Token,
		map[string]any{"username": "synthetic-other", "role": "viewer", "password": "synthetic-password-0006"}); w.Code != http.StatusForbidden {
		t.Fatalf("a scope the token lacks = %d %s, want 403", w.Code, w.Body)
	}
	x.do(t, http.MethodPatch, "/api/v1/users/"+second.Id, map[string]any{"role": "viewer"}, admin)
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("token after the owner's downgrade = %d %s, want 403", w.Code, w.Body)
	}
}

func TestTokenAcceptedFromBearer(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	tok := x.createToken(t, admin, map[string]any{"name": "n", "scopes": []string{"users:read"}})
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "Authorization", bearer(tok.Token), nil); w.Code != http.StatusOK {
		t.Fatalf("bearer = %d %s", w.Code, w.Body)
	}
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "Authorization", "bearer "+tok.Token, nil); w.Code != http.StatusOK {
		t.Fatalf("lower-case scheme = %d %s", w.Code, w.Body)
	}
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "Authorization", bearer(tok.Token[:len(tok.Token)-1]+"x"), nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret = %d %s, want 401", w.Code, w.Body)
	}
}

// TestTokenAltHeaderBehindBasicAuth: a Basic Auth proxy owns the
// Authorization header; the token travels in X-TLD-Token and the Basic
// credentials are never an identity.
func TestTokenAltHeaderBehindBasicAuth(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	tok := x.createToken(t, admin, map[string]any{"name": "n", "scopes": []string{"users:read"}})
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(adminName+":"+adminPassword))

	req := request(t, http.MethodGet, "/api/v1/users", nil, nil)
	req.Header.Set("Authorization", basic)
	req.Header.Set("X-TLD-Token", tok.Token)
	if w := x.serve(req); w.Code != http.StatusOK {
		t.Fatalf("token behind Basic = %d %s", w.Code, w.Body)
	}
	req = request(t, http.MethodGet, "/api/v1/users", nil, nil)
	req.Header.Set("Authorization", basic)
	if w := x.serve(req); w.Code != http.StatusUnauthorized {
		t.Fatalf("Basic credentials alone = %d %s, want 401", w.Code, w.Body)
	}
	req = request(t, http.MethodGet, "/api/v1/users", nil, admin)
	req.Header.Set("Authorization", basic)
	if w := x.serve(req); w.Code != http.StatusOK {
		t.Fatalf("session cookie behind Basic = %d %s", w.Code, w.Body)
	}
	// A proxy's own bearer credential does not stop the cookie either.
	req = request(t, http.MethodGet, "/api/v1/users", nil, admin)
	req.Header.Set("Authorization", "Bearer synthetic-proxy-credential")
	if w := x.serve(req); w.Code != http.StatusOK {
		t.Fatalf("session cookie behind a proxy bearer = %d %s", w.Code, w.Body)
	}
}

func TestConflictingTokenHeadersRejected(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createToken(t, admin, map[string]any{"name": "a", "scopes": []string{"users:read"}})
	b := x.createToken(t, admin, map[string]any{"name": "b", "scopes": []string{"users:read"}})
	req := request(t, http.MethodGet, "/api/v1/users", nil, nil)
	req.Header.Set("Authorization", bearer(a.Token))
	req.Header.Set("X-TLD-Token", b.Token)
	if w := x.serve(req); w.Code != http.StatusUnauthorized || errorBody(t, w).Error != "token_conflict" {
		t.Fatalf("two tokens = %d %s, want 401 token_conflict", w.Code, w.Body)
	}
	req = request(t, http.MethodGet, "/api/v1/users", nil, nil)
	req.Header.Set("Authorization", bearer(a.Token))
	req.Header.Set("X-TLD-Token", a.Token)
	if w := x.serve(req); w.Code != http.StatusOK {
		t.Fatalf("the same token twice = %d %s", w.Code, w.Body)
	}
}

func TestDisableUserRevokesTokensAndSessions(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	second := x.createUserRole(t, admin, secondAdmin, secondPassword, "admin")
	cookies := x.signIn(t, secondAdmin, secondPassword)
	tok := x.createToken(t, cookies, map[string]any{"name": "n", "scopes": []string{"users:read"}})
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+second.Id, map[string]any{"disabled": true}, admin); w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
	if code := status(t, x, http.MethodGet, "/api/v1/users", cookies); code != http.StatusUnauthorized {
		t.Fatalf("session after disable = %d, want 401", code)
	}
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("token after disable = %d %s, want 401", w.Code, w.Body)
	}
	// Enabling the user again does not bring the token back.
	x.do(t, http.MethodPatch, "/api/v1/users/"+second.Id, map[string]any{"disabled": false}, admin)
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("token after re-enable = %d %s, want 401", w.Code, w.Body)
	}
	var revoked int
	if err := rawDB(t, x).QueryRow(`SELECT count(*) FROM api_tokens WHERE id = ? AND revoked_at IS NOT NULL`, tok.Id).Scan(&revoked); err != nil || revoked != 1 {
		t.Fatalf("token row revoked = %d (%v)", revoked, err)
	}
}

func sessionList(t *testing.T, w *httptest.ResponseRecorder) gen.SessionList {
	t.Helper()
	var l gen.SessionList
	if w.Code != http.StatusOK {
		t.Fatalf("sessions = %d %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

// TestDeviceSessionListOwnOnly: users see and revoke only their own
// sessions; administrators list and revoke anyone's.
func TestDeviceSessionListOwnOnly(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	v1 := x.signIn(t, userName, userPassword)
	v2 := x.signIn(t, userName, userPassword)

	own := sessionList(t, x.do(t, http.MethodGet, "/api/v1/sessions", nil, v1))
	if len(own.Items) != 2 {
		t.Fatalf("viewer sees %d sessions, want 2", len(own.Items))
	}
	current := 0
	for _, s := range own.Items {
		if s.Kind == nil || *s.Kind != gen.SessionKindWeb || !s.IpPrefix.IsSpecified() || s.IpPrefix.IsNull() {
			t.Fatalf("session = %+v, want kind web and an IP prefix", s)
		}
		if s.Current {
			current++
		}
	}
	if current != 1 {
		t.Fatalf("%d sessions marked current, want 1", current)
	}
	adminSessions := sessionList(t, x.do(t, http.MethodGet, "/api/v1/sessions", nil, admin))
	if code := status(t, x, http.MethodDelete, "/api/v1/sessions/"+adminSessions.Items[0].Id, v1); code != http.StatusNotFound {
		t.Fatalf("viewer revoking the admin's session = %d, want 404", code)
	}
	if code := status(t, x, http.MethodGet, "/api/v1/users/"+u.Id+"/sessions", v1); code != http.StatusForbidden {
		t.Fatalf("viewer listing a user's sessions = %d, want 403", code)
	}

	theirs := sessionList(t, x.do(t, http.MethodGet, "/api/v1/users/"+u.Id+"/sessions", nil, admin))
	if len(theirs.Items) != 2 || theirs.Items[0].Current || theirs.Items[1].Current {
		t.Fatalf("admin view = %+v", theirs.Items)
	}
	if code := status(t, x, http.MethodGet, "/api/v1/users/usr_missing/sessions", admin); code != http.StatusNotFound {
		t.Fatalf("unknown user = %d, want 404", code)
	}
	var v2ID string
	for _, s := range sessionList(t, x.do(t, http.MethodGet, "/api/v1/sessions", nil, v2)).Items {
		if s.Current {
			v2ID = s.Id
		}
	}
	if code := status(t, x, http.MethodDelete, "/api/v1/users/"+u.Id+"/sessions/"+v2ID, admin); code != http.StatusNoContent {
		t.Fatalf("admin revoke = %d", code)
	}
	if code := status(t, x, http.MethodGet, "/api/v1/sessions", v2); code != http.StatusUnauthorized {
		t.Fatalf("revoked session = %d, want 401", code)
	}

	// Sign out everywhere else keeps only the caller's session.
	v3 := x.signIn(t, userName, userPassword)
	if code := status(t, x, http.MethodDelete, "/api/v1/sessions", v1); code != http.StatusNoContent {
		t.Fatalf("sign out elsewhere = %d", code)
	}
	if code := status(t, x, http.MethodGet, "/api/v1/sessions", v3); code != http.StatusUnauthorized {
		t.Fatalf("other session after sign-out elsewhere = %d, want 401", code)
	}
	if l := sessionList(t, x.do(t, http.MethodGet, "/api/v1/sessions", nil, v1)); len(l.Items) != 1 || !l.Items[0].Current {
		t.Fatalf("after sign-out elsewhere = %+v", l.Items)
	}
	if code := status(t, x, http.MethodDelete, "/api/v1/sessions", v1); code != http.StatusNoContent {
		t.Fatalf("repeating sign out elsewhere = %d", code)
	}
}

// TestRepeatedSignOutIdempotent: signing out twice changes nothing more;
// the second answers 401 as the contract says, never an error.
func TestRepeatedSignOutIdempotent(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	other := x.signIn(t, adminName, adminPassword)
	if code := status(t, x, http.MethodDelete, "/api/v1/sessions/current", admin); code != http.StatusNoContent {
		t.Fatalf("sign-out = %d", code)
	}
	for range 2 {
		if code := status(t, x, http.MethodDelete, "/api/v1/sessions/current", admin); code != http.StatusUnauthorized {
			t.Fatalf("repeated sign-out = %d, want 401", code)
		}
	}
	if code := status(t, x, http.MethodGet, "/api/v1/sessions", other); code != http.StatusOK {
		t.Fatalf("the other session = %d after repeated sign-outs", code)
	}
}

// TestTokenRequestNotBlockedByCSRF: a token request without a cookie is
// not a browser's, so cross-site headers do not stop it; with the session
// cookie it is checked like a browser's.
func TestTokenRequestNotBlockedByCSRF(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	tok := x.createToken(t, admin, map[string]any{"name": "n", "scopes": []string{"users:read", "users:write"}})
	body := map[string]any{"username": "synthetic-script-user", "role": "viewer", "password": "synthetic-password-0007"}
	req := request(t, http.MethodPost, "/api/v1/users", body, nil)
	req.Header.Set("X-TLD-Token", tok.Token)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://attacker.example.test")
	if w := x.serve(req); w.Code != http.StatusCreated {
		t.Fatalf("token write with cross-site headers = %d %s", w.Code, w.Body)
	}
	body["username"] = "synthetic-script-user-2"
	req = request(t, http.MethodPost, "/api/v1/users", body, admin)
	req.Header.Set("X-TLD-Token", tok.Token)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if w := x.serve(req); w.Code != http.StatusForbidden {
		t.Fatalf("token and cookie with cross-site headers = %d %s, want 403", w.Code, w.Body)
	}
}

// TestTokenCannotManageCredentials: managing tokens and sessions needs a
// session, so a leaked token cannot mint another or hide itself.
func TestTokenCannotManageCredentials(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	tok := x.createToken(t, admin, map[string]any{"name": "n", "scopes": []string{"account:read", "account:write"}})
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/me/tokens"},
		{http.MethodPost, "/api/v1/me/tokens"},
		{http.MethodDelete, "/api/v1/me/tokens/" + tok.Id},
		{http.MethodGet, "/api/v1/sessions"},
		{http.MethodDelete, "/api/v1/sessions"},
		{http.MethodGet, "/api/v1/me/totp"},
		{http.MethodPost, "/api/v1/me/recovery-codes"},
	} {
		w := x.withToken(t, c.method, c.path, "X-TLD-Token", tok.Token, map[string]any{"name": "n", "scopes": []string{"account:read"}})
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s with a token = %d %s, want 403", c.method, c.path, w.Code, w.Body)
		}
	}
	if code := status(t, x, http.MethodDelete, "/api/v1/me/tokens/"+tok.Id, admin); code != http.StatusNoContent {
		t.Fatalf("revoke = %d", code)
	}
	if code := status(t, x, http.MethodDelete, "/api/v1/me/tokens/"+tok.Id, admin); code != http.StatusNotFound {
		t.Fatalf("revoke again = %d, want 404", code)
	}
	if w := x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token = %d, want 401", w.Code)
	}
}

// TestNoTokenInLogs creates, uses, misuses and revokes tokens, then looks
// for the token text and its secret in the logs.
func TestNoTokenInLogs(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	tok := x.createToken(t, admin, map[string]any{"name": "n", "scopes": []string{"users:read"}})
	other := x.createToken(t, admin, map[string]any{"name": "m", "scopes": []string{"users:read"}})
	x.withToken(t, http.MethodGet, "/api/v1/users", "Authorization", bearer(tok.Token), nil)
	x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", other.Token, nil)
	x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token[:len(tok.Token)-2]+"zz", nil)
	req := request(t, http.MethodGet, "/api/v1/users", nil, nil)
	req.Header.Set("Authorization", bearer(tok.Token))
	req.Header.Set("X-TLD-Token", other.Token)
	x.serve(req)
	x.do(t, http.MethodDelete, "/api/v1/me/tokens/"+tok.Id, nil, admin)
	x.withToken(t, http.MethodGet, "/api/v1/users", "X-TLD-Token", tok.Token, nil)

	logs := x.logs.String()
	for _, created := range []newToken{tok, other} {
		_, secret, _ := strings.Cut(created.Token[4:], "_")
		if strings.Contains(logs, created.Token) || strings.Contains(logs, secret) || strings.Contains(logs, "tld_"+created.Id) {
			t.Errorf("logs hold API token %s or its secret", created.Id)
		}
	}
	if !strings.Contains(logs, `"status":401`) {
		t.Fatalf("expected refused requests in the logs:\n%s", logs)
	}
}

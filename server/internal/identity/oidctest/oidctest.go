// Package oidctest is an in-process OpenID Connect provider for tests. It
// serves discovery, a key set, an authorization endpoint that signs the
// configured user in at once (or refuses), a token endpoint that checks
// the client, the redirect URI and the PKCE verifier, and an end-session
// endpoint. ID tokens are signed with RS256 test keys made at start.
//
// It is a test double, not a provider: it keeps everything in memory and
// knows one client.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// User is an account at the provider.
type User struct {
	Subject           string
	Email             string
	EmailVerified     bool
	PreferredUsername string
	Name              string
	Groups            []string
}

// AuthRequest is what the authorization endpoint last received.
type AuthRequest struct {
	ClientID, RedirectURI, Scope, State, Nonce string
	CodeChallenge, CodeChallengeMethod         string
}

// Provider is a running test provider. Change its fields only through its
// methods; they are safe for concurrent use.
type Provider struct {
	// URL is the issuer, the server's base URL.
	URL          string
	ClientID     string
	ClientSecret string

	srv *httptest.Server
	mu  sync.Mutex
	key *rsa.PrivateKey
	kid string
	old []*rsa.PrivateKey // keys still published after a rotation
	// user signs in at the authorization endpoint; nil refuses.
	user   *User
	deny   bool
	codes  map[string]grant
	last   AuthRequest
	mutate func(claims map[string]any)
	ttl    time.Duration
	now    func() time.Time
}

type grant struct {
	user        User
	nonce       string
	challenge   string
	redirectURI string
	expires     time.Time
}

// New starts a provider for clientID and clientSecret and stops it when
// the test ends.
func New(t testing.TB, clientID, clientSecret string) *Provider {
	t.Helper()
	p := &Provider{ClientID: clientID, ClientSecret: clientSecret, codes: map[string]grant{},
		ttl: 5 * time.Minute, now: time.Now}
	p.key, p.kid = newKey(t), "key-1"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", p.keys)
	mux.HandleFunc("GET /auth", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /end-session", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	p.srv = httptest.NewServer(mux)
	p.URL = p.srv.URL
	t.Cleanup(p.srv.Close)
	return p
}

func newKey(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// SignInAs makes the authorization endpoint sign u in.
func (p *Provider) SignInAs(u User) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.user, p.deny = &u, false
}

// Deny makes the authorization endpoint answer access_denied.
func (p *Provider) Deny() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deny = true
}

// Mutate changes the claims of every ID token issued from now on.
func (p *Provider) Mutate(f func(claims map[string]any)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mutate = f
}

// RotateKeys signs from now on with a new key under a new key ID. With
// keepOld the old key stays in the key set.
func (p *Provider) RotateKeys(t testing.TB, keepOld bool) {
	k := newKey(t)
	p.mu.Lock()
	defer p.mu.Unlock()
	if keepOld {
		p.old = append(p.old, p.key)
	} else {
		p.old = nil
	}
	p.key = k
	p.kid = fmt.Sprintf("key-%d", len(p.old)+2)
}

// LastAuthRequest returns what the authorization endpoint last received.
func (p *Provider) LastAuthRequest() AuthRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// Close stops the server, so discovery and token calls fail.
func (p *Provider) Close() { p.srv.Close() }

// Client returns an HTTP client that reaches the provider.
func (p *Provider) Client() *http.Client { return p.srv.Client() }

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/auth",
		"token_endpoint":                        p.URL + "/token",
		"jwks_uri":                              p.URL + "/keys",
		"end_session_endpoint":                  p.URL + "/end-session",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"openid", "profile", "email", "groups"},
	})
}

func jwk(k *rsa.PrivateKey, kid string) map[string]any {
	return map[string]any{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
	}
}

func (p *Provider) keys(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	keys := []any{jwk(p.key, p.kid)}
	for i, k := range p.old {
		keys = append(keys, jwk(k, fmt.Sprintf("key-%d", i+1)))
	}
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := AuthRequest{ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), Scope: q.Get("scope"),
		State: q.Get("state"), Nonce: q.Get("nonce"), CodeChallenge: q.Get("code_challenge"),
		CodeChallengeMethod: q.Get("code_challenge_method")}
	p.mu.Lock()
	p.last = req
	user, deny := p.user, p.deny
	p.mu.Unlock()
	if req.ClientID != p.ClientID || req.RedirectURI == "" || q.Get("response_type") != "code" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	back, err := url.Parse(req.RedirectURI)
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	v := back.Query()
	v.Set("state", req.State)
	if deny || user == nil {
		v.Set("error", "access_denied")
		back.RawQuery = v.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
		return
	}
	code := randomString()
	p.mu.Lock()
	p.codes[code] = grant{user: *user, nonce: req.Nonce, challenge: req.CodeChallenge, redirectURI: req.RedirectURI,
		expires: p.now().Add(time.Minute)}
	p.mu.Unlock()
	v.Set("code", code)
	v.Set("iss", p.URL)
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		tokenError(w, "invalid_request")
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != p.ClientID || subtle.ConstantTimeCompare([]byte(secret), []byte(p.ClientSecret)) != 1 {
		tokenError(w, "invalid_client")
		return
	}
	p.mu.Lock()
	g, found := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code"))
	p.mu.Unlock()
	if r.PostForm.Get("grant_type") != "authorization_code" || !found || p.now().After(g.expires) ||
		r.PostForm.Get("redirect_uri") != g.redirectURI {
		tokenError(w, "invalid_grant")
		return
	}
	// PKCE: a challenge was sent, so only its verifier redeems the code.
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if g.challenge == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		tokenError(w, "invalid_grant")
		return
	}
	idToken, err := p.sign(g)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": randomString(), "token_type": "Bearer", "expires_in": 300, "id_token": idToken,
	})
}

// sign issues an RS256 ID token for the grant.
func (p *Provider) sign(g grant) (string, error) {
	p.mu.Lock()
	key, kid, mutate, ttl, now := p.key, p.kid, p.mutate, p.ttl, p.now()
	p.mu.Unlock()
	claims := map[string]any{
		"iss": p.URL, "sub": g.user.Subject, "aud": p.ClientID, "iat": now.Unix(), "exp": now.Add(ttl).Unix(),
		"nonce": g.nonce, "email": g.user.Email, "email_verified": g.user.EmailVerified,
		"preferred_username": g.user.PreferredUsername, "name": g.user.Name,
	}
	if g.user.Groups != nil {
		claims["groups"] = g.user.Groups
	}
	if mutate != nil {
		mutate(claims)
	}
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func tokenError(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomString() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

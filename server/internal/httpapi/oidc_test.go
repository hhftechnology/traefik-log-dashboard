package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity/oidctest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// Synthetic OpenID Connect values: test fixtures, not real secrets.
const (
	oidcClientID     = "synthetic-client"
	oidcClientSecret = "synthetic-client-secret-0001"
	publicURL        = "https://dashboard.example.test"
	appRedirect      = "com.example.dashboard:/oauth/callback"
)

type oidcOptions struct {
	autoCreate bool
	roleMap    map[string]string
	basePath   string
	// down starts the dashboard with the provider stopped.
	down bool
	// tamper changes a pending sign-in as it is taken.
	tamper func(*store.OIDCPending)
}

// oidcSite is a dashboard with a completed setup and OpenID Connect sign-in
// against an in-process provider.
type oidcSite struct {
	*site
	idp   *oidctest.Provider
	oidc  *identity.OIDC
	store *sqlite.Store
	clock *clock
}

// tamperStore lets a test change a pending sign-in, as an attacker with
// write access to the state would, to check the server's own checks.
type tamperStore struct {
	store.OIDC
	tamper func(*store.OIDCPending)
}

func (s tamperStore) TakePending(ctx context.Context, h string, now time.Time) (store.OIDCPending, error) {
	p, err := s.OIDC.TakePending(ctx, h, now)
	if err == nil && s.tamper != nil {
		s.tamper(&p)
	}
	return p, err
}

func newOIDCSite(t *testing.T, o oidcOptions) *oidcSite {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	logs := &bytes.Buffer{}
	log := logging.New(logs, slog.LevelDebug)
	st, err := statedir.Open(ctx, statedir.Options{Dir: filepath.Join(dataDir, "v4", "dashboard"), LegacyRoot: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	open := identity.Limit{Burst: 1 << 20, Every: time.Millisecond}
	setup, err := identity.NewSetup(ctx, identity.SetupOptions{StateDir: st.Dir, Store: s.Setup(), Logger: log, ClientLimit: open, GlobalLimit: open})
	if err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(filepath.Join(st.Dir, identity.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	clk := &clock{t: time.Now()}
	svc, err := identity.NewService(identity.ServiceOptions{
		Store: s, Session: session.Options{Cookie: session.CookieOptions{BasePath: o.basePath}, Now: clk.now},
		Logger: log, ClientLimit: open, AccountLimit: open,
	})
	if err != nil {
		t.Fatal(err)
	}
	idp := oidctest.New(t, oidcClientID, oidcClientSecret)
	oidcStore := store.OIDC(s.OIDC())
	if o.tamper != nil {
		oidcStore = tamperStore{OIDC: oidcStore, tamper: o.tamper}
	}
	provider, err := identity.NewOIDC(identity.OIDCOptions{
		Config: identity.OIDCConfig{
			Issuer: idp.URL, ClientID: oidcClientID, ClientSecret: oidcClientSecret,
			Scopes: []string{"openid", "profile", "email", "groups"}, GroupsClaim: "groups", RoleMap: o.roleMap,
			AutoCreate: o.autoCreate, RedirectURL: publicURL + o.basePath + "/api/v1/auth/oidc/callback",
			PostLogoutURL: publicURL + o.basePath + "/", BasePath: o.basePath, MobileRedirects: []string{appRedirect},
		},
		Store: oidcStore, Users: s.Users(), Sessions: svc.Sessions, Logger: log, HTTPClient: idp.Client(), Now: clk.now,
		ClientLimit: open, Audit: svc.Audit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if o.down {
		idp.Close()
	} else if err := provider.Discover(ctx); err != nil {
		t.Fatal(err)
	}
	svc.OIDC = provider
	api := httpapi.NewHandler(httpapi.Options{
		Logger: log, MaxBodyBytes: 1 << 20, Setup: setup, UI: config.UISettings{BasePath: o.basePath},
		Auth: svc.Sessions, Accounts: func() *identity.Service { return svc },
	})
	x := &oidcSite{site: &site{api: api, store: s, logs: logs, dir: st.Dir, setup: strings.TrimSpace(string(token))},
		idp: idp, oidc: provider, store: s, clock: clk}
	w := x.do(t, http.MethodPost, o.basePath+"/api/v1/setup", map[string]string{
		"setupToken": x.setup, "username": adminName, "password": adminPassword,
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	return x
}

// flow is one sign-in through the provider.
type flow struct {
	start    *httptest.ResponseRecorder
	cookie   *http.Cookie // the flow cookie start set
	callback string       // the URL the provider sent the browser back to
	result   *httptest.ResponseRecorder
}

// begin opens the start URL and follows the provider's answer, without
// calling the dashboard's callback.
func (x *oidcSite) begin(t *testing.T, query string, cookies []*http.Cookie) *flow {
	t.Helper()
	f := &flow{start: x.do(t, http.MethodGet, "/api/v1/auth/oidc/start?"+query, nil, cookies)}
	if f.start.Code != http.StatusFound {
		t.Fatalf("start = %d %s", f.start.Code, f.start.Body)
	}
	f.cookie = cookieByName(f.start.Result().Cookies(), session.FlowCookieName)
	if f.cookie == nil {
		t.Fatalf("start set no flow cookie: %v", f.start.Header().Values("Set-Cookie"))
	}
	client := x.idp.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Get(f.start.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("provider answered %d", res.StatusCode)
	}
	f.callback = res.Header.Get("Location")
	return f
}

// finish calls the dashboard's callback with the cookies given.
func (x *oidcSite) finish(t *testing.T, f *flow, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(f.callback)
	if err != nil {
		t.Fatal(err)
	}
	f.result = x.do(t, http.MethodGet, u.RequestURI(), nil, cookies)
	return f.result
}

// signIn runs a whole web sign-in and returns the flow; the callback's
// answer is in flow.result.
func (x *oidcSite) oidcSignIn(t *testing.T, query string) *flow {
	t.Helper()
	f := x.begin(t, query, nil)
	x.finish(t, f, []*http.Cookie{f.cookie})
	return f
}

// sessionCookie returns the session cookie a callback set, or nil.
func sessionCookie(w *httptest.ResponseRecorder) *http.Cookie {
	ck := cookieByName(w.Result().Cookies(), session.CookieName)
	if ck == nil || ck.Value == "" {
		return nil
	}
	return ck
}

// current returns the signed-in user of a session cookie.
func (x *oidcSite) current(t *testing.T, ck *http.Cookie) gen.Session {
	t.Helper()
	w := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, []*http.Cookie{ck})
	if w.Code != http.StatusOK {
		t.Fatalf("current session = %d %s", w.Code, w.Body)
	}
	var s gen.Session
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// signedIn checks that the callback signed in and returns the user.
func (x *oidcSite) signedIn(t *testing.T, f *flow) *gen.SessionUser {
	t.Helper()
	if f.result.Code != http.StatusFound {
		t.Fatalf("callback = %d %s", f.result.Code, f.result.Body)
	}
	ck := sessionCookie(f.result)
	if ck == nil {
		t.Fatalf("callback set no session (Location %s)", f.result.Header().Get("Location"))
	}
	return x.current(t, ck).User
}

// refused checks that the callback sent the browser back with code and
// set no session.
func refused(t *testing.T, f *flow, code string) {
	t.Helper()
	if f.result.Code != http.StatusFound {
		t.Fatalf("callback = %d %s, want a redirect", f.result.Code, f.result.Body)
	}
	if ck := sessionCookie(f.result); ck != nil {
		t.Fatal("a refused callback set a session")
	}
	loc, err := url.Parse(f.result.Header().Get("Location"))
	if err != nil || loc.Query().Get("oidc_error") != code {
		t.Fatalf("callback redirect = %s, want oidc_error=%s", f.result.Header().Get("Location"), code)
	}
}

var alice = oidctest.User{Subject: "sub-alice", Email: "alice@example.test", EmailVerified: true,
	PreferredUsername: "alice", Name: "Alice Example", Groups: []string{"ops"}}

// TestOIDCLoginBindsIssuerSubject signs in through the provider and checks
// that the account is found again by issuer and subject: a new email at
// the provider still finds it, a new subject with the old email does not.
func TestOIDCLoginBindsIssuerSubject(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	f := x.oidcSignIn(t, "returnTo=/overview")
	if got := f.result.Header().Get("Location"); got != "/overview" {
		t.Fatalf("callback redirect = %q, want /overview", got)
	}
	first := x.signedIn(t, f)
	if first.Username != "alice" || first.Role != "viewer" || first.AgentAccess.All || len(first.AgentAccess.AgentIds) != 0 {
		t.Fatalf("new user = %+v", first)
	}

	moved := alice
	moved.Email, moved.PreferredUsername = "alice@new.example.test", "alice-renamed"
	x.idp.SignInAs(moved)
	if again := x.signedIn(t, x.oidcSignIn(t, "")); again.Id != first.Id {
		t.Fatalf("same subject, new email: user %s, want %s", again.Id, first.Id)
	}

	other := alice
	other.Subject = "sub-mallory"
	x.idp.SignInAs(other)
	if u := x.signedIn(t, x.oidcSignIn(t, "")); u.Id == first.Id {
		t.Fatal("another subject with the same email signed in as the first user")
	}
}

// TestOIDCStateReplayRejected replays a callback that already signed in.
func TestOIDCStateReplayRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	f := x.oidcSignIn(t, "")
	x.signedIn(t, f)
	w := x.finish(t, f, []*http.Cookie{f.cookie})
	if w.Code != http.StatusBadRequest || errorBody(t, w).Error != "bad_request" || sessionCookie(w) != nil {
		t.Fatalf("replayed callback = %d %s", w.Code, w.Body)
	}
	// A made-up state is refused the same way.
	w = x.do(t, http.MethodGet, "/api/v1/auth/oidc/callback?state=synthetic-state&code=synthetic-code", nil, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown state = %d", w.Code)
	}
}

// TestOIDCCallbackOtherBrowserRejected sends a callback without the flow
// cookie: someone else's sign-in link must not sign this browser in.
func TestOIDCCallbackOtherBrowserRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	f := x.begin(t, "", nil)
	x.finish(t, f, nil)
	refused(t, f, "sign_in_failed")
}

func TestOIDCNonceMismatchRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	x.idp.Mutate(func(c map[string]any) { c["nonce"] = "synthetic-other-nonce" })
	refused(t, x.oidcSignIn(t, ""), "sign_in_failed")
}

// TestOIDCMissingPKCERejected checks that the authorization request
// carries an S256 challenge and that a code redeemed without the matching
// verifier is refused.
func TestOIDCMissingPKCERejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true,
		tamper: func(p *store.OIDCPending) { p.PKCEVerifier = strings.Repeat("A", 43) }})
	x.idp.SignInAs(alice)
	f := x.oidcSignIn(t, "")
	req := x.idp.LastAuthRequest()
	if req.CodeChallengeMethod != "S256" || len(req.CodeChallenge) != 43 || req.Nonce == "" || req.State == "" {
		t.Fatalf("authorization request = %+v", req)
	}
	refused(t, f, "sign_in_failed")
}

func TestOIDCWrongAudienceRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	x.idp.Mutate(func(c map[string]any) { c["aud"] = "synthetic-other-client" })
	refused(t, x.oidcSignIn(t, ""), "sign_in_failed")
}

func TestOIDCIssuerMismatchRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	x.idp.Mutate(func(c map[string]any) { c["iss"] = "https://idp.example.test" })
	refused(t, x.oidcSignIn(t, ""), "sign_in_failed")
	// The callback's own iss parameter (RFC 9207) must name the issuer too.
	x.idp.Mutate(nil)
	f := x.begin(t, "", nil)
	u, _ := url.Parse(f.callback)
	q := u.Query()
	q.Set("iss", "https://idp.example.test")
	u.RawQuery = q.Encode()
	f.callback = u.String()
	x.finish(t, f, []*http.Cookie{f.cookie})
	refused(t, f, "sign_in_failed")
}

// TestOIDCExpiredTokenRejected checks the ID token's expiry against the
// server's clock (oidc.Config.Now): the provider's tokens last five
// minutes and the callback arrives six minutes later, while the sign-in
// itself is still within its ten minutes.
func TestOIDCExpiredTokenRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	f := x.begin(t, "", nil)
	x.clock.add(6 * time.Minute)
	x.finish(t, f, []*http.Cookie{f.cookie})
	refused(t, f, "sign_in_failed")
	// Past ten minutes the sign-in itself is gone.
	f = x.begin(t, "", nil)
	x.clock.add(11 * time.Minute)
	if w := x.finish(t, f, []*http.Cookie{f.cookie}); w.Code != http.StatusBadRequest {
		t.Fatalf("callback after the sign-in expired = %d", w.Code)
	}
}

func TestOIDCDeniedConsent(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.Deny()
	refused(t, x.oidcSignIn(t, "returnTo=/overview"), "access_denied")
}

// TestOIDCGroupChangeUpdatesRole maps groups to roles and changes the
// user's groups between sign-ins.
func TestOIDCGroupChangeUpdatesRole(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true, roleMap: map[string]string{"ops": "operator", "admins": "admin"}})
	u := alice
	for _, c := range []struct {
		groups []string
		role   gen.Role
	}{
		{[]string{"ops"}, "operator"},
		{[]string{"ops", "admins"}, "admin"},
		{[]string{"staff"}, "viewer"},
		{nil, "viewer"},
		{[]string{"ops"}, "operator"},
	} {
		u.Groups = c.groups
		x.idp.SignInAs(u)
		if got := x.signedIn(t, x.oidcSignIn(t, "")); got.Role != c.role {
			t.Fatalf("groups %v: role %s, want %s", c.groups, got.Role, c.role)
		}
	}
}

// TestOIDCKeyRotation rotates the provider's signing key between sign-ins;
// the server fetches the new key set for the unknown key ID.
func TestOIDCKeyRotation(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	first := x.signedIn(t, x.oidcSignIn(t, ""))
	x.idp.RotateKeys(t, false)
	if again := x.signedIn(t, x.oidcSignIn(t, "")); again.Id != first.Id {
		t.Fatalf("after rotation user %s, want %s", again.Id, first.Id)
	}
}

// TestOIDCNoLinkByEmail signs in with a provider account that names an
// existing local user: it never becomes that user.
func TestOIDCNoLinkByEmail(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{})
	taker := oidctest.User{Subject: "sub-taker", Email: adminName + "@example.test", EmailVerified: true, PreferredUsername: adminName}
	x.idp.SignInAs(taker)
	refused(t, x.oidcSignIn(t, ""), "not_linked")

	x = newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(taker)
	u := x.signedIn(t, x.oidcSignIn(t, ""))
	if u.Username == adminName || u.Role != "viewer" || !strings.HasPrefix(u.Username, adminName+"-") {
		t.Fatalf("provider account with the admin's name became %+v", u)
	}
	// The administrator still signs in locally and is unchanged.
	admin := x.signIn(t, adminName, adminPassword)
	if cur := x.current(t, admin[0]); cur.User.Role != "admin" || cur.User.Id == u.Id {
		t.Fatalf("administrator after the provider sign-in = %+v", cur.User)
	}
}

// TestOIDCLinkExistingAccount links a provider account to the signed-in
// administrator, who can then sign in through the provider.
func TestOIDCLinkExistingAccount(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{})
	x.idp.SignInAs(alice)
	if w := x.do(t, http.MethodGet, "/api/v1/auth/oidc/start?intent=link", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("link without a session = %d", w.Code)
	}
	admin := x.signIn(t, adminName, adminPassword)
	f := x.begin(t, "intent=link&returnTo=/settings", admin)
	if w := x.finish(t, f, append([]*http.Cookie{f.cookie}, admin...)); w.Code != http.StatusFound ||
		w.Header().Get("Location") != "/settings" || sessionCookie(w) != nil {
		t.Fatalf("link callback = %d %s %v", w.Code, w.Header().Get("Location"), w.Header().Values("Set-Cookie"))
	}
	if u := x.signedIn(t, x.oidcSignIn(t, "")); u.Username != adminName || u.Role != "admin" {
		t.Fatalf("sign-in after linking = %+v", u)
	}
	// The same provider account can't be linked to a second user.
	x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	f = x.begin(t, "intent=link", viewer)
	x.finish(t, f, append([]*http.Cookie{f.cookie}, viewer...))
	refused(t, f, "link_conflict")
}

// TestLocalLoginDuringIdPOutage starts the dashboard while the provider
// is down: local sign-in works and the sign-in methods say so.
func TestLocalLoginDuringIdPOutage(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true, down: true})
	w := x.do(t, http.MethodGet, "/api/v1/auth/methods", nil, nil)
	var m gen.AuthMethods
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != http.StatusOK {
		t.Fatalf("methods = %d %s", w.Code, w.Body)
	}
	if !m.Local || !m.Oidc.Enabled || m.Oidc.Available {
		t.Fatalf("methods during the outage = %+v", m)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/auth/oidc/start", nil, nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("start during the outage = %d", w.Code)
	}
	if err := x.oidc.Discover(context.Background()); err == nil {
		t.Fatal("discovery succeeded against a stopped provider")
	}
	admin := x.signIn(t, adminName, adminPassword)
	if cur := x.current(t, admin[0]); cur.User.Role != "admin" {
		t.Fatalf("local administrator = %+v", cur.User)
	}
}

// TestOIDCSignOut signs out of a provider session and of a local one.
func TestOIDCSignOut(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	f := x.oidcSignIn(t, "")
	ck := sessionCookie(f.result)
	w := x.do(t, http.MethodPost, "/api/v1/auth/oidc/sign-out", nil, []*http.Cookie{ck})
	var out struct {
		RedirectURL *string `json:"redirectUrl"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || out.RedirectURL == nil {
		t.Fatalf("sign-out = %d %s", w.Code, w.Body)
	}
	u, err := url.Parse(*out.RedirectURL)
	if err != nil || u.Scheme+"://"+u.Host+u.Path != x.idp.URL+"/end-session" ||
		u.Query().Get("client_id") != oidcClientID || u.Query().Get("post_logout_redirect_uri") != publicURL+"/" {
		t.Fatalf("end-session URL = %s", *out.RedirectURL)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, []*http.Cookie{ck}); w.Code != http.StatusUnauthorized {
		t.Fatalf("after sign-out current session = %d", w.Code)
	}
	admin := x.signIn(t, adminName, adminPassword)
	w = x.do(t, http.MethodPost, "/api/v1/auth/oidc/sign-out", nil, admin)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"redirectUrl":null}` {
		t.Fatalf("local user's sign-out = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodPost, "/api/v1/auth/oidc/sign-out", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("sign-out without a session = %d", w.Code)
	}
}

// pkcePair is an app's verifier and its S256 challenge.
func pkcePair(seed string) (verifier, challenge string) {
	verifier = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(seed, 32)[:32]))
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// mobileCode runs a mobile sign-in and returns the app code.
func (x *oidcSite) mobileCode(t *testing.T, challenge string) string {
	t.Helper()
	q := url.Values{"client": {"mobile"}, "appChallenge": {challenge}, "redirect": {appRedirect}, "appState": {"synthetic-app-state"}}
	f := x.begin(t, q.Encode(), nil)
	w := x.finish(t, f, []*http.Cookie{f.cookie})
	if w.Code != http.StatusFound || sessionCookie(w) != nil {
		t.Fatalf("mobile callback = %d, cookies %v", w.Code, w.Header().Values("Set-Cookie"))
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Scheme+":"+loc.Path != appRedirect || loc.Query().Get("app_state") != "synthetic-app-state" {
		t.Fatalf("mobile redirect = %s", w.Header().Get("Location"))
	}
	code := loc.Query().Get("app_code")
	if len(code) != 43 {
		t.Fatalf("app code is %d characters", len(code))
	}
	return code
}

func (x *oidcSite) exchange(t *testing.T, code, verifier string) *httptest.ResponseRecorder {
	t.Helper()
	return x.do(t, http.MethodPost, "/api/v1/auth/mobile/exchange", map[string]string{
		"appCode": code, "appVerifier": verifier, "deviceName": "Example phone"}, nil)
}

// TestMobileAppCodeSingleUseAndBound checks that an app code works once,
// only with the verifier of its challenge and only within 60 seconds,
// and that it gives a device session.
func TestMobileAppCodeSingleUseAndBound(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	verifier, challenge := pkcePair("a")
	other, _ := pkcePair("b")

	code := x.mobileCode(t, challenge)
	if w := x.exchange(t, code, other); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong verifier = %d %s", w.Code, w.Body)
	}
	if w := x.exchange(t, code, verifier); w.Code != http.StatusUnauthorized {
		t.Fatalf("code after a wrong verifier = %d, want it burned", w.Code)
	}

	code = x.mobileCode(t, challenge)
	w := x.exchange(t, code, verifier)
	if w.Code != http.StatusCreated {
		t.Fatalf("exchange = %d %s", w.Code, w.Body)
	}
	var out gen.MobileSession
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Token == nil || len(*out.Token) != 43 ||
		out.Session.User == nil || out.Session.User.Username != "alice" {
		t.Fatalf("exchange answer = %s", w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("the device token answer may be cached")
	}
	s, _, err := x.store.Sessions().Lookup(context.Background(), session.Hash(*out.Token))
	if err != nil || s.Kind != store.SessionDevice || s.DeviceLabel != "Example phone" {
		t.Fatalf("stored device session = %+v, %v", s, err)
	}
	if w := x.exchange(t, code, verifier); w.Code != http.StatusUnauthorized {
		t.Fatalf("second exchange = %d", w.Code)
	}

	code = x.mobileCode(t, challenge)
	x.clock.add(61 * time.Second)
	if w := x.exchange(t, code, verifier); w.Code != http.StatusUnauthorized {
		t.Fatalf("exchange after 61 seconds = %d", w.Code)
	}
	if w := x.exchange(t, "short", verifier); w.Code != http.StatusBadRequest || errorBody(t, w).Details == nil {
		t.Fatalf("malformed code = %d %s", w.Code, w.Body)
	}
}

func TestMobileRedirectNotAllowlistedRejected(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	_, challenge := pkcePair("a")
	for name, q := range map[string]url.Values{
		"other redirect":   {"client": {"mobile"}, "appChallenge": {challenge}, "redirect": {"https://evil.example.test/cb"}},
		"prefix of one":    {"client": {"mobile"}, "appChallenge": {challenge}, "redirect": {appRedirect + "/more"}},
		"no challenge":     {"client": {"mobile"}, "redirect": {appRedirect}},
		"plain challenge":  {"client": {"mobile"}, "appChallenge": {"plain"}, "redirect": {appRedirect}},
		"unknown client":   {"client": {"desktop"}},
		"absolute return":  {"returnTo": {"https://evil.example.test/"}},
		"protocol return":  {"returnTo": {"//evil.example.test/"}},
		"backslash return": {"returnTo": {"/\\evil.example.test"}},
	} {
		w := x.do(t, http.MethodGet, "/api/v1/auth/oidc/start?"+q.Encode(), nil, nil)
		if w.Code != http.StatusBadRequest || errorBody(t, w).Error != "validation_failed" ||
			cookieByName(w.Result().Cookies(), session.FlowCookieName) != nil {
			t.Errorf("%s: start = %d %s", name, w.Code, w.Body)
		}
	}
}

// TestOIDCReturnToUnderBasePath serves the dashboard under /logs.
func TestOIDCReturnToUnderBasePath(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true, basePath: "/logs"})
	if w := x.do(t, http.MethodGet, "/api/v1/auth/oidc/start?returnTo=/other", nil, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("return path outside the base path = %d", w.Code)
	}
	x.idp.SignInAs(alice)
	f := x.oidcSignIn(t, "")
	if got := f.result.Header().Get("Location"); got != "/logs/" {
		t.Fatalf("default return = %q", got)
	}
	if req := x.idp.LastAuthRequest(); req.RedirectURI != publicURL+"/logs/api/v1/auth/oidc/callback" {
		t.Fatalf("redirect URI = %s", req.RedirectURI)
	}
}

// TestOIDCSecretsNotLogged runs web and mobile sign-ins, a refusal and a
// sign-out, then looks for every credential in the logs and the stored
// sign-in state.
func TestOIDCSecretsNotLogged(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	web := x.oidcSignIn(t, "")
	webCode, _ := url.Parse(web.callback)
	sess := sessionCookie(web.result)
	verifier, challenge := pkcePair("c")
	appCode := x.mobileCode(t, challenge)
	w := x.exchange(t, appCode, verifier)
	var out gen.MobileSession
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Token == nil {
		t.Fatalf("exchange = %d %s", w.Code, w.Body)
	}
	pending := x.begin(t, "", nil)
	pendingURL, _ := url.Parse(pending.callback)
	x.idp.Mutate(func(c map[string]any) { c["aud"] = "synthetic-other-client" })
	refused(t, x.oidcSignIn(t, ""), "sign_in_failed")
	x.do(t, http.MethodPost, "/api/v1/auth/oidc/sign-out", nil, []*http.Cookie{sess})

	secrets := map[string]string{
		"client secret":   oidcClientSecret,
		"web code":        webCode.Query().Get("code"),
		"web state":       webCode.Query().Get("state"),
		"flow cookie":     web.cookie.Value,
		"session secret":  sess.Value,
		"app code":        appCode,
		"app verifier":    verifier,
		"device token":    *out.Token,
		"pending state":   pendingURL.Query().Get("state"),
		"pending binding": pending.cookie.Value,
	}
	logs := x.logs.String()
	for name, s := range secrets {
		if s == "" {
			t.Fatalf("%s is empty", name)
		}
		if strings.Contains(logs, s) {
			t.Errorf("logs hold the %s", name)
		}
	}
	for _, want := range []string{"signed in with OpenID Connect", "device signed in with OpenID Connect", "OpenID Connect sign-in refused"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q", want)
		}
	}
	// The stored state of the pending sign-in holds hashes, not its state
	// or binding.
	db := rawDB(t, x.site)
	var row string
	if err := db.QueryRow(`SELECT state_hash || binding_hash FROM oidc_pending`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, secrets["pending state"]) || strings.Contains(row, secrets["pending binding"]) ||
		!strings.Contains(row, session.Hash(secrets["pending state"])) {
		t.Fatal("the pending sign-in is not stored by hashes only")
	}
}

// TestOIDCNotConfigured checks the answers when no provider is set.
func TestOIDCNotConfigured(t *testing.T) {
	x := newSite(t)
	w := x.do(t, http.MethodGet, "/api/v1/auth/methods", nil, nil)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"local":true,"oidc":{"available":false,"enabled":false}}` {
		t.Fatalf("methods = %d %s", w.Code, w.Body)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/auth/oidc/start"},
		{http.MethodGet, "/api/v1/auth/oidc/callback?state=x"},
		{http.MethodPost, "/api/v1/auth/mobile/exchange"},
	} {
		if w := x.do(t, c.method, c.path, map[string]string{}, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d", c.method, c.path, w.Code)
		}
	}
	admin := x.signIn(t, adminName, adminPassword)
	if w := x.do(t, http.MethodPost, "/api/v1/auth/oidc/sign-out", nil, admin); w.Code != http.StatusOK {
		t.Fatalf("sign-out without a provider = %d", w.Code)
	}
}

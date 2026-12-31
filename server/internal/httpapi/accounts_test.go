package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite" // read raw rows

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/alerts"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// Synthetic credentials: test fixtures, not real secrets.
const (
	adminName     = "synthetic-admin"
	adminPassword = "synthetic-password-0001"
	userName      = "synthetic-viewer"
	userPassword  = "synthetic-password-0002"
	newPassword   = "synthetic-password-0003"
)

// clock is a fake time source for session expiry.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type siteOptions struct {
	basePath string
	limit    identity.Limit // zero means no practical limit
	// hasher replaces the password hasher, for tests that sign in often.
	hasher identity.PasswordHasher
	clock  *clock
	// metrics, when set, serves the metrics operations from the site's
	// store.
	metrics func(t *testing.T, s store.Store) httpapi.MetricsSource
	// agentsEnvOnly refuses every agent change, as
	// DASHBOARD_AGENTS_ENV_ONLY does.
	agentsEnvOnly bool
	// archive serves the raw archive from the site's store; audit, when
	// set, receives audit events.
	archive bool
	audit   httpapi.AuditFunc
	// agentHealth, when set, serves the agent health operations.
	agentHealth func(t *testing.T, s store.Store) httpapi.AgentHealthSource
	// alerts serves the alert operations and notification destinations
	// from the site's store; allowPrivateHooks lets test messages reach
	// private addresses, such as a local receiver.
	alerts            bool
	allowPrivateHooks bool
	// agentOps, when set, serves the forwarded agent operations (T11.5).
	agentOps func(t *testing.T, s store.Store) httpapi.AgentOpsSource
	// settings, when set, serves GET and PATCH /settings and the stored
	// client settings (T21.4).
	settings func(s store.Store) httpapi.SettingsService
	// trusted lists the trusted proxies; forwardedUser names the
	// forwarded user header (both T09.8).
	trusted       string
	forwardedUser string
	// agent, when set, serves the log stream of agent-1 from it with the
	// site's accounts.
	agent *agentclient.Client
	// geography, when set, serves the GeoIP status and lookups.
	geography httpapi.GeographySource
	// releases and agentVersions, when set, serve the update check
	// status and refresh, and the versions report (T23.2).
	releases      httpapi.ReleasesSource
	agentVersions releases.AgentSource
}

// site is a dashboard with a completed setup, served by the real API.
type site struct {
	api   http.Handler
	logs  *bytes.Buffer
	dir   string // the state directory
	setup string // the setup token, kept to look for it in logs
	store store.Store
	// archive is the raw archive when siteOptions.archive is set.
	archive *archive.Service
	// channels sends notifications when siteOptions.alerts is set.
	channels *delivery.Channels
}

// newSite opens a state directory and SQLite store the way the dashboard
// does, enrolls the first administrator and returns the API.
func newSite(t *testing.T, opts ...siteOptions) *site {
	t.Helper()
	var o siteOptions
	if len(opts) > 0 {
		o = opts[0]
	}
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
	setup, err := identity.NewSetup(ctx, identity.SetupOptions{
		StateDir: st.Dir, Store: s.Setup(), Logger: log, ClientLimit: open, GlobalLimit: open, Hasher: o.hasher,
	})
	if err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(filepath.Join(st.Dir, identity.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	limit := o.limit
	if limit.Burst == 0 {
		limit = open
	}
	so := session.Options{Cookie: session.CookieOptions{BasePath: o.basePath}}
	if o.clock != nil {
		so.Now = o.clock.now
	}
	key, err := identity.LoadSecretKey(identity.SecretKeySource{StateDir: st.Dir, MayGenerate: true})
	if err != nil {
		t.Fatal(err)
	}
	trusted := proxyheaders.MustParse(o.trusted)
	svc, err := identity.NewService(identity.ServiceOptions{
		Store: s, Session: so, Logger: log, ClientLimit: limit, AccountLimit: limit, Key: key, Hasher: o.hasher,
		ForwardedUser: proxyheaders.ForwardedUser{Header: o.forwardedUser, Trusted: trusted},
	})
	if err != nil {
		t.Fatal(err)
	}
	var metrics httpapi.MetricsProvider
	if o.metrics != nil {
		src := o.metrics(t, s)
		metrics = func() httpapi.MetricsSource { return src }
	}
	var arch *archive.Service
	var archiveProvider httpapi.ArchiveProvider
	if o.archive {
		arch = &archive.Service{Store: s.Archive(), Settings: &archive.SettingsStore{Store: s.Settings()}, Logger: log}
		if o.clock != nil {
			arch.Now = o.clock.now
		}
		if err := arch.Start(ctx); err != nil {
			t.Fatal(err)
		}
		archiveProvider = func() *archive.Service { return arch }
	}
	var health httpapi.AgentHealthSource
	if o.agentHealth != nil {
		health = o.agentHealth(t, s)
	}
	var alertsProvider httpapi.AlertsProvider
	var channels *delivery.Channels
	if o.alerts {
		channels = &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: o.allowPrivateHooks}, Key: key}
		svc := &httpapi.AlertsService{Store: s, Scheduler: &alerts.Scheduler{Store: s,
			Summaries: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps}}, Channels: channels}
		if o.clock != nil {
			svc.Now = o.clock.now
		}
		alertsProvider = func() *httpapi.AlertsService { return svc }
	}
	var ops httpapi.AgentOpsSource
	if o.agentOps != nil {
		ops = o.agentOps(t, s)
	}
	var settingsProvider httpapi.SettingsProvider
	if o.settings != nil {
		svc := o.settings(s)
		settingsProvider = func() httpapi.SettingsService { return svc }
	}
	changes := policy.NewChanges()
	var sh httpapi.StreamHandler
	if o.agent != nil {
		done := make(chan struct{})
		h := stream.New(stream.Options{
			Auth: svc, Policy: policy.StoreSource{Access: s.Access()}, Changes: changes,
			Agent: &stream.Agent{ID: "agent-1", Client: o.agent}, Logger: log, PingInterval: time.Second,
			MaxDuration: time.Minute, Hub: stream.HubOptions{Grace: 200 * time.Millisecond}, Done: done,
		})
		t.Cleanup(func() { close(done); h.Hubs().Wait() })
		sh = h
	}
	api := httpapi.NewHandler(httpapi.Options{
		Logger: log, MaxBodyBytes: 1 << 20, Setup: setup, UI: config.UISettings{BasePath: o.basePath},
		Auth: svc, Accounts: func() *identity.Service { return svc },
		Policy: policy.StoreSource{Access: s.Access()}, Changes: changes,
		Metrics: metrics, Retention: retentionFor(s, o.clock), AgentHealth: health, AgentOps: ops,
		Archive: archiveProvider, Audit: o.audit, Alerts: alertsProvider, Stream: sh, TrustedProxies: trusted,
		Geography: o.geography, Releases: o.releases, AgentVersions: o.agentVersions,
		Agents: func() *agents.Service {
			return &agents.Service{Agents: s.Agents(), Selection: s.Selection(), EnvOnly: o.agentsEnvOnly}
		},
		AuditLog: func() store.Audit { return s.Audit() },
		Settings: settingsProvider,
	})
	x := &site{api: api, logs: logs, dir: st.Dir, setup: strings.TrimSpace(string(token)), store: s, archive: arch,
		channels: channels}
	w := x.do(t, http.MethodPost, "/api/v1/setup", map[string]string{
		"setupToken": x.setup, "username": adminName, "password": adminPassword,
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	return x
}

// request builds a request with the cookies given and a JSON body.
func request(t *testing.T, method, path string, body any, cookies []*http.Cookie) *http.Request {
	t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

func (x *site) serve(req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	x.api.ServeHTTP(w, req)
	return w
}

// do sends one request with the cookies given, as a browser on the same
// origin would.
func (x *site) do(t *testing.T, method, path string, body any, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return x.serve(request(t, method, path, body, cookies))
}

func (x *site) trySignIn(t *testing.T, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	return x.do(t, http.MethodPost, "/api/v1/sessions", map[string]string{"username": username, "password": password}, nil)
}

// signIn signs in and returns the session cookies.
func (x *site) signIn(t *testing.T, username, password string) []*http.Cookie {
	t.Helper()
	w := x.trySignIn(t, username, password)
	if w.Code != http.StatusCreated {
		t.Fatalf("sign-in = %d %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("sign-in set no cookie")
	}
	return cookies
}

// createUser has the administrator create a viewer.
func (x *site) createUser(t *testing.T, admin []*http.Cookie, username, password string) gen.User {
	t.Helper()
	w := x.do(t, http.MethodPost, "/api/v1/users", map[string]any{"username": username, "role": "viewer", "password": password}, admin)
	if w.Code != http.StatusCreated {
		t.Fatalf("create user = %d %s", w.Code, w.Body)
	}
	var u gen.User
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func status(t *testing.T, x *site, method, path string, cookies []*http.Cookie) int {
	t.Helper()
	return x.do(t, method, path, nil, cookies).Code
}

func errorBody(t *testing.T, w *httptest.ResponseRecorder) gen.Error {
	t.Helper()
	var e gen.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("body is not an Error: %s", w.Body)
	}
	return e
}

// TestLocalSignInSessionLifecycle signs in with the first administrator,
// calls a protected operation, signs out and calls it again.
func TestLocalSignInSessionLifecycle(t *testing.T) {
	x := newSite(t)
	cookies := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, cookies)
	if w.Code != http.StatusOK {
		t.Fatalf("current session = %d %s", w.Code, w.Body)
	}
	var cur gen.Session
	if err := json.Unmarshal(w.Body.Bytes(), &cur); err != nil {
		t.Fatal(err)
	}
	if !cur.Current || cur.User == nil || cur.User.Username != adminName || cur.User.Role != "admin" || !cur.User.AgentAccess.All {
		t.Fatalf("current session = %+v", cur)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/users", nil, cookies); w.Code != http.StatusOK {
		t.Fatalf("list users = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodDelete, "/api/v1/sessions/current", nil, cookies); w.Code != http.StatusNoContent {
		t.Fatalf("sign-out = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/users", nil, cookies); w.Code != http.StatusUnauthorized {
		t.Fatalf("after sign-out list users = %d, want 401", w.Code)
	}
}

// TestProtectedRouteRequiresSession checks that once setup is done, every
// protected operation refuses a caller with no session (#185, D#206).
func TestProtectedRouteRequiresSession(t *testing.T) {
	x := newSite(t)
	forged := []*http.Cookie{{Name: "tld_session", Value: "synthetic-session-0001"}}
	for _, path := range []string{"/api/v1/users", "/api/v1/agents", "/api/v1/sessions/current", "/api/v1/settings"} {
		for _, cookies := range [][]*http.Cookie{nil, forged} {
			w := x.do(t, http.MethodGet, path, nil, cookies)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("GET %s with %d cookies = %d, want 401", path, len(cookies), w.Code)
			}
		}
	}
	// What stays open: probes, the version, client settings, setup and
	// sign-in itself.
	for _, path := range []string{"/api/v1/health/live", "/api/v1/version", "/api/v1/settings/client", "/api/v1/setup"} {
		if got := status(t, x, http.MethodGet, path, nil); got != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, got)
		}
	}
}

func TestLoginGenericErrors(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+u.Id, map[string]any{"disabled": true}, admin); w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
	var first gen.Error
	for i, try := range [][2]string{
		{"synthetic-nobody", adminPassword},    // unknown user
		{adminName, "synthetic-password-9999"}, // wrong password
		{userName, userPassword},               // right password, disabled user
	} {
		w := x.trySignIn(t, try[0], try[1])
		if w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
			t.Fatalf("case %d: %d %s, cookies %v", i, w.Code, w.Body, w.Result().Cookies())
		}
		e := errorBody(t, w)
		e.RequestId = ""
		if i == 0 {
			first = e
		} else if e.Error != first.Error || e.Message != first.Message || e.Details != nil {
			t.Fatalf("case %d answers %+v, case 0 answered %+v", i, e, first)
		}
	}
}

func TestLoginRateLimited(t *testing.T) {
	x := newSite(t, siteOptions{limit: identity.Limit{Burst: 2, Every: time.Hour}})
	for range 2 {
		if w := x.trySignIn(t, adminName, "synthetic-password-9999"); w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password = %d", w.Code)
		}
	}
	// The limit holds even for the right password, and before any hash.
	w := x.trySignIn(t, adminName, adminPassword)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("third attempt = %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if e := errorBody(t, w); e.Error != "rate_limited" {
		t.Fatalf("error = %+v", e)
	}
}

func cookieByName(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSessionCookieFlags(t *testing.T) {
	cases := []struct {
		name, base, proto string
		wantName, path    string
		secure            bool
	}{
		{"root over HTTP", "", "", session.CookieName, "/", false},
		{"root over HTTPS", "", "https", session.HostCookieName, "/", true},
		{"subpath over HTTPS", "/logs", "https", session.CookieName, "/logs", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x := newSite(t, siteOptions{basePath: c.base})
			req := request(t, http.MethodPost, c.base+"/api/v1/sessions", map[string]string{"username": adminName, "password": adminPassword}, nil)
			if c.proto != "" {
				req.Header.Set("X-Forwarded-Proto", c.proto)
			}
			w := x.serve(req)
			if w.Code != http.StatusCreated {
				t.Fatalf("sign-in = %d %s", w.Code, w.Body)
			}
			ck := cookieByName(w.Result().Cookies(), c.wantName)
			if ck == nil {
				t.Fatalf("no %s cookie in %v", c.wantName, w.Header().Values("Set-Cookie"))
			}
			if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != c.path || ck.Secure != c.secure ||
				ck.Domain != "" || ck.MaxAge <= 0 || len(ck.Value) != 43 {
				t.Fatalf("cookie = %+v (Set-Cookie %q)", ck, w.Header().Get("Set-Cookie"))
			}
			t.Logf("Set-Cookie: %s", strings.Replace(w.Header().Get("Set-Cookie"), ck.Value, "<redacted>", 1))
			req = request(t, http.MethodGet, c.base+"/api/v1/sessions/current", nil, []*http.Cookie{ck})
			if w := x.serve(req); w.Code != http.StatusOK {
				t.Fatalf("cookie not accepted back: %d", w.Code)
			}
		})
	}
}

func TestSessionRotatedOnLogin(t *testing.T) {
	x := newSite(t)
	first := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodPost, "/api/v1/sessions", map[string]string{"username": adminName, "password": adminPassword}, first)
	if w.Code != http.StatusCreated {
		t.Fatalf("second sign-in = %d", w.Code)
	}
	second := w.Result().Cookies()
	if second[0].Value == first[0].Value {
		t.Fatal("sign-in kept the session the browser came with")
	}
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", first); got != http.StatusUnauthorized {
		t.Fatalf("old session = %d, want 401", got)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", second); got != http.StatusOK {
		t.Fatalf("new session = %d, want 200", got)
	}
}

func TestSessionIdleAndAbsoluteExpiry(t *testing.T) {
	c := &clock{t: time.Now().UTC()}
	x := newSite(t, siteOptions{clock: c})
	idle := x.signIn(t, adminName, adminPassword)
	busy := x.signIn(t, adminName, adminPassword)
	c.add(session.DefaultIdleTimeout - time.Minute)
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", busy); got != http.StatusOK {
		t.Fatalf("busy session before idle expiry = %d", got)
	}
	c.add(2 * time.Minute)
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", idle); got != http.StatusUnauthorized {
		t.Fatalf("idle session after 12h = %d, want 401", got)
	}
	// Used every 11 hours, the busy session lives until its absolute age.
	for elapsed := session.DefaultIdleTimeout + time.Minute; elapsed+11*time.Hour < session.DefaultMaxAge; elapsed += 11 * time.Hour {
		c.add(11 * time.Hour)
		if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", busy); got != http.StatusOK {
			t.Fatalf("busy session at %s = %d, want 200", elapsed+11*time.Hour, got)
		}
	}
	c.add(11 * time.Hour)
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", busy); got != http.StatusUnauthorized {
		t.Fatalf("busy session past 30 days = %d, want 401", got)
	}
}

func TestLogoutInvalidatesServerSide(t *testing.T) {
	x := newSite(t)
	cookies := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodDelete, "/api/v1/sessions/current", nil, cookies)
	if w.Code != http.StatusNoContent {
		t.Fatalf("sign-out = %d", w.Code)
	}
	if ck := w.Result().Cookies(); len(ck) != 1 || ck[0].MaxAge >= 0 || ck[0].Value != "" {
		t.Fatalf("sign-out did not clear the cookie: %v", ck)
	}
	// A client that keeps the old cookie anyway is refused by the server.
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", cookies); got != http.StatusUnauthorized {
		t.Fatalf("old cookie after sign-out = %d, want 401", got)
	}
	if got := status(t, x, http.MethodDelete, "/api/v1/sessions/current", cookies); got != http.StatusUnauthorized {
		t.Fatalf("second sign-out = %d, want 401", got)
	}
	db := rawDB(t, x)
	var revoked int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE revoked_at IS NOT NULL`).Scan(&revoked); err != nil || revoked != 1 {
		t.Fatalf("revoked sessions = %d, %v; want 1", revoked, err)
	}
}

func TestPasswordChangeRevokesOtherSessions(t *testing.T) {
	x := newSite(t)
	here := x.signIn(t, adminName, adminPassword)
	there := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodPost, "/api/v1/me/password", map[string]string{"currentPassword": "synthetic-password-9999", "newPassword": newPassword}, here)
	if w.Code != http.StatusUnprocessableEntity || (*errorBody(t, w).Details)["field"] != "currentPassword" {
		t.Fatalf("wrong current password = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/me/password", map[string]string{"currentPassword": adminPassword, "newPassword": "too-short"}, here)
	if w.Code != http.StatusUnprocessableEntity || (*errorBody(t, w).Details)["field"] != "newPassword" {
		t.Fatalf("short new password = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/me/password", map[string]string{"currentPassword": adminPassword, "newPassword": newPassword}, here)
	if w.Code != http.StatusNoContent {
		t.Fatalf("change = %d %s", w.Code, w.Body)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", here); got != http.StatusOK {
		t.Fatalf("session that changed the password = %d, want 200", got)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", there); got != http.StatusUnauthorized {
		t.Fatalf("other session = %d, want 401", got)
	}
	if got := x.trySignIn(t, adminName, adminPassword).Code; got != http.StatusUnauthorized {
		t.Fatalf("old password signs in: %d", got)
	}
	x.signIn(t, adminName, newPassword)
}

func TestDisabledUserSessionsRejected(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	if u.Role != "viewer" || u.AgentAccess.All || len(u.AgentAccess.AgentIds) != 0 || len(u.Grants) != 0 {
		t.Fatalf("new user is not least privilege: %+v", u)
	}
	viewer := x.signIn(t, userName, userPassword)
	if got := status(t, x, http.MethodGet, "/api/v1/users", viewer); got != http.StatusForbidden {
		t.Fatalf("viewer lists users: %d, want 403", got)
	}
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+u.Id, map[string]any{"disabled": true}, admin); w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", viewer); got != http.StatusUnauthorized {
		t.Fatalf("disabled user's session = %d, want 401", got)
	}
	if got := x.trySignIn(t, userName, userPassword).Code; got != http.StatusUnauthorized {
		t.Fatalf("disabled user signs in: %d", got)
	}
}

func TestUserAdministration(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodPost, "/api/v1/users", map[string]any{"username": userName, "role": "viewer", "password": "short-password"}, admin)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("14-character password = %d, want 422", w.Code)
	}
	w = x.do(t, http.MethodPost, "/api/v1/users", map[string]any{"username": userName, "role": "viewer", "password": userPassword,
		"grants": []string{"logs:everything"}}, admin)
	if w.Code != http.StatusUnprocessableEntity || (*errorBody(t, w).Details)["field"] != "grants" {
		t.Fatalf("unknown grant = %d %s, want 422 on grants", w.Code, w.Body)
	}
	u := x.createUser(t, admin, userName, userPassword)
	if w := x.do(t, http.MethodPost, "/api/v1/users", map[string]any{"username": userName, "role": "viewer", "password": userPassword}, admin); w.Code != http.StatusConflict {
		t.Fatalf("taken username = %d, want 409", w.Code)
	}
	var page gen.UserPage
	w = x.do(t, http.MethodGet, "/api/v1/users?limit=1", nil, admin)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || !page.NextCursor.IsSpecified() || page.NextCursor.IsNull() {
		t.Fatalf("first page = %s", w.Body)
	}
	next, _ := page.NextCursor.Get()
	w = x.do(t, http.MethodGet, "/api/v1/users?limit=1&cursor="+next, nil, admin)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].Username != userName || !page.NextCursor.IsNull() {
		t.Fatalf("second page = %s", w.Body)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/users?cursor=forged", admin); got != http.StatusBadRequest {
		t.Fatalf("forged cursor = %d", got)
	}

	// The only administrator can't be demoted, disabled or deleted.
	cur := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, admin)
	var me gen.Session
	_ = json.Unmarshal(cur.Body.Bytes(), &me)
	for _, body := range []map[string]any{{"role": "viewer"}, {"disabled": true}} {
		if w := x.do(t, http.MethodPatch, "/api/v1/users/"+me.User.Id, body, admin); w.Code != http.StatusConflict {
			t.Fatalf("PATCH self %v = %d, want 409", body, w.Code)
		}
	}
	if got := status(t, x, http.MethodDelete, "/api/v1/users/"+me.User.Id, admin); got != http.StatusConflict {
		t.Fatalf("delete last admin = %d, want 409", got)
	}
	// An administrator's reset ends the user's sessions.
	viewer := x.signIn(t, userName, userPassword)
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+u.Id, map[string]any{"password": newPassword, "displayName": "Viewer"}, admin); w.Code != http.StatusOK {
		t.Fatalf("reset = %d %s", w.Code, w.Body)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", viewer); got != http.StatusUnauthorized {
		t.Fatalf("session after reset = %d, want 401", got)
	}
	x.signIn(t, userName, newPassword)
	if got := status(t, x, http.MethodDelete, "/api/v1/users/"+u.Id, admin); got != http.StatusNoContent {
		t.Fatalf("delete = %d", got)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/users/"+u.Id, admin); got != http.StatusNotFound {
		t.Fatalf("deleted user = %d", got)
	}
}

func TestAuthenticatedResponsesNoStore(t *testing.T) {
	x := newSite(t)
	cookies := x.signIn(t, adminName, adminPassword)
	for _, path := range []string{"/api/v1/sessions/current", "/api/v1/sessions", "/api/v1/users", "/api/v1/agents", "/api/v1/users/usr_missing"} {
		w := x.do(t, http.MethodGet, path, nil, cookies)
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("GET %s (%d): Cache-Control = %q, want no-store", path, w.Code, got)
		}
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	x := newSite(t)
	cookies := x.signIn(t, adminName, adminPassword)
	body := map[string]string{"currentPassword": adminPassword, "newPassword": newPassword}
	for name, set := range map[string]func(*http.Request){
		"fetch metadata": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"origin":         func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example.test") },
	} {
		req := request(t, http.MethodPost, "/api/v1/me/password", body, cookies)
		set(req)
		if w := x.serve(req); w.Code != http.StatusForbidden || errorBody(t, w).Error != "forbidden" {
			t.Fatalf("%s: %d %s, want 403", name, w.Code, w.Body)
		}
		req = request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"username": adminName, "password": adminPassword}, nil)
		set(req)
		if w := x.serve(req); w.Code != http.StatusForbidden {
			t.Fatalf("%s sign-in: %d, want 403", name, w.Code)
		}
	}
	req := request(t, http.MethodPost, "/api/v1/me/password", body, cookies)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if w := x.serve(req); w.Code != http.StatusNoContent {
		t.Fatalf("same-origin change = %d %s", w.Code, w.Body)
	}
}

// rawDB opens the store's database file read-only, to read rows as they
// are stored.
func rawDB(t *testing.T, x *site) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(x.dir, sqlite.FileName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestNoCredentialsInLogs goes through setup, failed and successful
// sign-ins, a password change and an administrator's reset, then looks
// for every secret in the logs and, as stored rows, in the database.
func TestNoCredentialsInLogs(t *testing.T) {
	x := newSite(t)
	x.trySignIn(t, adminName, "synthetic-password-9999")
	x.trySignIn(t, "synthetic-nobody", "synthetic-password-9998")
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	x.do(t, http.MethodPost, "/api/v1/me/password", map[string]string{"currentPassword": userPassword, "newPassword": newPassword}, viewer)
	x.do(t, http.MethodPatch, "/api/v1/users/"+u.Id, map[string]any{"password": "synthetic-password-0004"}, admin)

	logs := x.logs.String()
	secrets := []string{adminPassword, userPassword, newPassword, "synthetic-password-0004", "synthetic-password-9999",
		"synthetic-password-9998", x.setup, admin[0].Value, viewer[0].Value, session.Hash(admin[0].Value)}
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("logs hold a secret (%d characters)", len(s))
		}
	}
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "sign-in refused") && (strings.Contains(line, adminName) || strings.Contains(line, "synthetic-nobody")) {
			t.Errorf("a refused sign-in is logged with its username: %s", line)
		}
	}
	if !strings.Contains(logs, "sign-in refused") || !strings.Contains(logs, `"msg":"signed in"`) {
		t.Fatalf("expected sign-in records missing from logs:\n%s", logs)
	}

	// The store holds hashes only: no password, no session secret.
	db := rawDB(t, x)
	var dump strings.Builder
	for _, q := range []string{`SELECT id || username || password_hash FROM users`,
		`SELECT id || id_hash || user_id || COALESCE(ip_prefix, '') || COALESCE(user_agent, '') FROM sessions`} {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			dump.WriteString(s)
		}
		_ = rows.Close()
	}
	for _, s := range secrets[:len(secrets)-1] {
		if strings.Contains(dump.String(), s) {
			t.Errorf("a stored row holds a secret (%d characters)", len(s))
		}
	}
	if !strings.Contains(dump.String(), session.Hash(admin[0].Value)) {
		t.Fatal("the session is not stored by the hash of its secret")
	}
}

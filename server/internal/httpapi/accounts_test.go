package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// Synthetic credentials: test fixtures, not real secrets.
const (
	adminName     = "synthetic-admin"
	adminPassword = "synthetic-password-0001"
)

// site is a dashboard with a completed setup, served by the real API.
type site struct {
	api  http.Handler
	logs *bytes.Buffer
}

// newSite opens a state directory and SQLite store the way the dashboard
// does, enrolls the first administrator and returns the API.
func newSite(t *testing.T) *site {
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
	setup, err := identity.NewSetup(ctx, identity.SetupOptions{
		StateDir: st.Dir, Store: s.Setup(), Logger: log, ClientLimit: open, GlobalLimit: open,
	})
	if err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(filepath.Join(st.Dir, identity.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := identity.NewService(identity.ServiceOptions{
		Store: s, Logger: log, ClientLimit: open, AccountLimit: open,
	})
	if err != nil {
		t.Fatal(err)
	}
	api := httpapi.NewHandler(httpapi.Options{
		Logger: log, MaxBodyBytes: 1 << 20, Setup: setup,
		Auth: svc.Sessions, Accounts: func() *identity.Service { return svc },
	})
	x := &site{api: api, logs: logs}
	w := x.do(t, http.MethodPost, "/api/v1/setup", map[string]string{
		"setupToken": strings.TrimSpace(string(token)), "username": adminName, "password": adminPassword,
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	return x
}

// do sends one request with the cookies given, as a browser on the same
// origin would.
func (x *site) do(t *testing.T, method, path string, body any, cookies []*http.Cookie) *httptest.ResponseRecorder {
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
	w := httptest.NewRecorder()
	x.api.ServeHTTP(w, req)
	return w
}

// signIn signs in and returns the session cookies.
func (x *site) signIn(t *testing.T, username, password string) []*http.Cookie {
	t.Helper()
	w := x.do(t, http.MethodPost, "/api/v1/sessions", map[string]string{"username": username, "password": password}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("sign-in = %d %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("sign-in set no cookie")
	}
	return cookies
}

// TestLocalSignInSessionLifecycle signs in with the first administrator,
// calls a protected operation, signs out and calls it again.
func TestLocalSignInSessionLifecycle(t *testing.T) {
	x := newSite(t)
	cookies := x.signIn(t, adminName, adminPassword)
	if w := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, cookies); w.Code != http.StatusOK {
		t.Fatalf("current session = %d %s", w.Code, w.Body)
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
}

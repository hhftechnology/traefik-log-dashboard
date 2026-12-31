//go:build integration

package identity_test

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// Values of server/test/oidc/dex.yaml: synthetic, test only.
const (
	dexClientID     = "tld-test"
	dexClientSecret = "synthetic-dex-secret"
	dexPassword     = "synthetic-password-0001"
	dexCallback     = "http://dashboard.example.test/api/v1/auth/oidc/callback"
)

// errCallback stops the browser at the dashboard's callback, which this
// test hands to OIDC.Finish itself.
var errCallback = errors.New("reached the dashboard callback")

// TestOIDCRealRedirects signs two users in through a real provider (Dex,
// started from server/test/oidc/compose.yml): the test follows every
// redirect and fills the provider's login form with an HTTP client and a
// cookie jar, as a browser would. Dex's static users carry no groups, so
// both become viewers; group-to-role mapping is covered against the
// in-process provider (TestOIDCGroupChangeUpdatesRole). OIDC_TEST_ISSUER names the provider;
// without it the test is skipped, except in CI, where it fails.
func TestOIDCRealRedirects(t *testing.T) {
	issuer := os.Getenv("OIDC_TEST_ISSUER")
	if issuer == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("OIDC_TEST_ISSUER is not set; start server/test/oidc/compose.yml")
		}
		t.Skip("OIDC_TEST_ISSUER is not set; start server/test/oidc/compose.yml")
	}
	ctx := context.Background()
	dir := t.TempDir()
	st, err := statedir.Open(ctx, statedir.Options{Dir: filepath.Join(dir, "v4", "dashboard"), LegacyRoot: dir})
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	sessions := session.New(session.Options{Store: s.Sessions()})
	o, err := identity.NewOIDC(identity.OIDCOptions{
		Config: identity.OIDCConfig{
			Issuer: issuer, ClientID: dexClientID, ClientSecret: dexClientSecret,
			Scopes: []string{"openid", "profile", "email", "groups"}, GroupsClaim: "groups",
			AutoCreate:  true,
			RedirectURL: dexCallback, PostLogoutURL: "http://dashboard.example.test/",
		},
		Store: s.OIDC(), Users: s.Users(), Sessions: sessions,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Discover(ctx); err != nil {
		t.Fatalf("discovery: %v", err)
	}
	for _, c := range []struct {
		login, username, role string
	}{
		{"synthetic-ops@example.test", "synthetic-ops", store.RoleViewer},
		{"synthetic-admins@example.test", "synthetic-admins", store.RoleViewer},
	} {
		t.Run(c.username, func(t *testing.T) {
			started, err := o.Start(ctx, identity.StartRequest{Client: "192.0.2.0/24", Kind: store.OIDCClientWeb})
			if err != nil {
				t.Fatal(err)
			}
			callback := browse(t, started.AuthURL, c.login)
			t.Logf("redirect sequence ended at the callback with parameters %s", paramNames(callback))
			q := callback.Query()
			done, err := o.Finish(ctx, identity.Callback{State: q.Get("state"), Code: q.Get("code"), Error: q.Get("error"),
				Issuer: q.Get("iss"), Binding: started.Binding, Client: "192.0.2.0/24"})
			if err != nil {
				t.Fatalf("finish: %v", err)
			}
			if done.SignedIn == nil || done.Redirect != "/" {
				t.Fatalf("finished = %+v", done)
			}
			u := done.SignedIn.User
			if u.Username != c.username || u.Role != c.role {
				t.Fatalf("signed in as %s with role %s, want %s %s", u.Username, u.Role, c.username, c.role)
			}
			if _, _, err := sessions.Resolve(ctx, done.SignedIn.Secret); err != nil {
				t.Fatalf("the new session does not resolve: %v", err)
			}
			// Replaying the callback is refused.
			if _, err := o.Finish(ctx, identity.Callback{State: q.Get("state"), Code: q.Get("code"), Binding: started.Binding}); !errors.Is(err, identity.ErrOIDCState) {
				t.Fatalf("replay = %v", err)
			}
		})
	}
	// Dex has no end-session endpoint, so sign-out stays local.
	ops, err := s.Users().Credential(ctx, "synthetic-ops")
	if err != nil {
		t.Fatal(err)
	}
	if u, err := o.SignOutURL(ctx, ops.User.ID); err != nil || u != "" {
		t.Fatalf("sign-out URL = %q, %v", u, err)
	}
}

// formAction finds the login form's action in the provider's page.
var formAction = regexp.MustCompile(`<form[^>]*action="([^"]+)"`)

// browse opens the authorization URL, fills the provider's login form and
// returns the callback URL the provider redirected to.
func browse(t *testing.T, authURL, login string) *url.URL {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	var callback *url.URL
	client := &http.Client{Jar: jar, CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		// The path only: the query holds the code and the state.
		t.Logf("redirect to %s%s", req.URL.Host, req.URL.Path)
		if strings.HasPrefix(req.URL.String(), dexCallback) {
			callback = req.URL
			return errCallback
		}
		return nil
	}}
	if u, err := url.Parse(authURL); err == nil {
		t.Logf("open %s%s with parameters %s", u.Host, u.Path, paramNames(u))
	}
	res, err := client.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	m := formAction.FindSubmatch(page)
	if m == nil {
		t.Fatalf("no login form at %s (status %d)", res.Request.URL.Path, res.StatusCode)
	}
	action, err := res.Request.URL.Parse(html.UnescapeString(string(m[1])))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("post the login form to %s%s", action.Host, action.Path)
	res, err = client.PostForm(action.String(), url.Values{"login": {login}, "password": {dexPassword}})
	if !errors.Is(err, errCallback) {
		if err == nil {
			_ = res.Body.Close()
			t.Fatalf("login form answered %d without reaching the callback", res.StatusCode)
		}
		t.Fatal(err)
	}
	return callback
}

// paramNames lists a URL's query parameter names, never their values.
func paramNames(u *url.URL) string {
	var names []string
	for k := range u.Query() {
		names = append(names, k)
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

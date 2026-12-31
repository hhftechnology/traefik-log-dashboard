package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity/oidctest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// newcomer is a provider account no user is bound to yet.
func newcomer(n int, groups ...string) oidctest.User {
	name := fmt.Sprintf("synthetic-%d", n)
	return oidctest.User{Subject: "sub-" + name, Email: name + "@example.test", PreferredUsername: name, Groups: groups}
}

// callbackSweep stops the callback at each use of its context in turn,
// until it finishes untouched. An answer must be a finished sign-in, a
// redirect back with an error code or a server error, never a mix.
func callbackSweep(t *testing.T, x *oidcSite, begin func(t *testing.T, n int) (*flow, []*http.Cookie), done func(w *httptest.ResponseRecorder) bool) {
	t.Helper()
	failed := 0
	for n := 1; ; n++ {
		if n > 2000 {
			t.Fatal("the callback still fails after 2000 uses of its context")
		}
		f, cookies := begin(t, n)
		u, err := url.Parse(f.callback)
		if err != nil {
			t.Fatal(err)
		}
		req := request(t, http.MethodGet, u.RequestURI(), nil, append([]*http.Cookie{f.cookie}, cookies...))
		ctx := dieAt(req.Context(), n)
		w := x.serve(req.WithContext(ctx))
		ended := ctx.Err() != nil
		ctx.cancel()
		refused := strings.Contains(w.Header().Get("Location"), "error=")
		switch {
		case w.Code >= 500:
			failed++
			checkFailure(t, "callback", n, w)
		case w.Code != http.StatusFound:
			t.Errorf("callback stopped at %d = %d %s", n, w.Code, w.Body)
		case refused:
			failed++
			if sessionCookie(w) != nil {
				t.Errorf("callback stopped at %d was refused but set a session", n)
			}
		case !done(w):
			t.Errorf("callback stopped at %d finished nothing: %v", n, w.Header())
		}
		if !ended {
			if refused || w.Code != http.StatusFound {
				t.Errorf("undisturbed callback = %d %s", w.Code, w.Header().Get("Location"))
			}
			break
		}
	}
	if failed == 0 {
		t.Error("the callback never failed")
	}
}

func TestOIDCCallbackReportsAStoreFailure(t *testing.T) {
	signedIn := func(w *httptest.ResponseRecorder) bool { return sessionCookie(w) != nil }
	roles := map[string]string{"ops": store.RoleOperator}
	t.Run("new user", func(t *testing.T) {
		t.Parallel()
		x := newOIDCSite(t, oidcOptions{autoCreate: true, roleMap: roles})
		callbackSweep(t, x, func(t *testing.T, n int) (*flow, []*http.Cookie) {
			x.idp.SignInAs(newcomer(n))
			return x.begin(t, "", nil), nil
		}, signedIn)
	})
	t.Run("changed role", func(t *testing.T) {
		t.Parallel()
		x := newOIDCSite(t, oidcOptions{autoCreate: true, roleMap: roles})
		callbackSweep(t, x, func(t *testing.T, n int) (*flow, []*http.Cookie) {
			x.idp.SignInAs(newcomer(n))
			x.signedIn(t, x.oidcSignIn(t, ""))
			x.idp.SignInAs(newcomer(n, "ops"))
			return x.begin(t, "", nil), nil
		}, signedIn)
	})
	t.Run("mobile", func(t *testing.T) {
		t.Parallel()
		x := newOIDCSite(t, oidcOptions{autoCreate: true})
		x.idp.SignInAs(alice)
		_, challenge := pkcePair("a")
		q := url.Values{"client": {"mobile"}, "appChallenge": {challenge}, "redirect": {appRedirect}}.Encode()
		callbackSweep(t, x, func(t *testing.T, _ int) (*flow, []*http.Cookie) { return x.begin(t, q, nil), nil },
			func(w *httptest.ResponseRecorder) bool {
				return strings.Contains(w.Header().Get("Location"), "app_code=") && sessionCookie(w) == nil
			})
	})
	t.Run("link", func(t *testing.T) {
		t.Parallel()
		x := newOIDCSite(t, oidcOptions{})
		admin := x.signIn(t, adminName, adminPassword)
		callbackSweep(t, x, func(t *testing.T, n int) (*flow, []*http.Cookie) {
			x.idp.SignInAs(newcomer(n))
			return x.begin(t, "intent=link&returnTo=/settings", admin), admin
		}, func(w *httptest.ResponseRecorder) bool { return w.Header().Get("Location") == "/settings" })
	})
}

func TestOIDCOperationsReportAStoreFailure(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	sweep(t, x.site, "start", func(t *testing.T) (*http.Request, int) {
		return request(t, http.MethodGet, "/api/v1/auth/oidc/start", nil, nil), http.StatusFound
	})
	verifier, challenge := pkcePair("a")
	sweep(t, x.site, "exchange", func(t *testing.T) (*http.Request, int) {
		return request(t, http.MethodPost, "/api/v1/auth/mobile/exchange", map[string]string{"appCode": x.mobileCode(t, challenge),
			"appVerifier": verifier, "deviceName": "Example phone"}, nil), http.StatusCreated
	})
	sweep(t, x.site, "sign out", func(t *testing.T) (*http.Request, int) {
		ck := sessionCookie(x.oidcSignIn(t, "").result)
		return request(t, http.MethodPost, "/api/v1/auth/oidc/sign-out", nil, []*http.Cookie{ck}), http.StatusOK
	})
}

// TestOIDCStartRefusesBadRequests checks the parameters a browser or an
// app can get wrong.
func TestOIDCStartRefusesBadRequests(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{basePath: "/logs"})
	_, challenge := pkcePair("a")
	mobile := func(change url.Values) url.Values {
		q := url.Values{"client": {"mobile"}, "appChallenge": {challenge}, "redirect": {appRedirect}}
		for k, v := range change {
			q[k] = v
		}
		return q
	}
	admin := x.do(t, http.MethodPost, "/logs/api/v1/sessions", map[string]string{"username": adminName, "password": adminPassword}, nil).Result().Cookies()
	for name, q := range map[string]url.Values{
		"unknown client":      {"client": {"synthetic"}},
		"unknown intent":      {"intent": {"synthetic"}},
		"other site":          {"returnTo": {"//evil.example.com"}},
		"backslash":           {"returnTo": {`/logs/\evil.example.com`}},
		"control character":   {"returnTo": {"/logs/\n"}},
		"unreadable path":     {"returnTo": {"/logs/%zz"}},
		"outside the base":    {"returnTo": {"/other"}},
		"dot segments":        {"returnTo": {"/logs/../other"}},
		"link from the app":   mobile(url.Values{"intent": {"link"}}),
		"long app state":      mobile(url.Values{"appState": {strings.Repeat("s", 257)}}),
		"short app challenge": mobile(url.Values{"appChallenge": {"short"}}),
	} {
		w := x.do(t, http.MethodGet, "/logs/api/v1/auth/oidc/start?"+q.Encode(), nil, admin)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	for name, body := range map[string]map[string]string{
		"short verifier":   {"appVerifier": "short"},
		"verifier letters": {"appVerifier": strings.Repeat("!", 43)},
		"no device name":   {"deviceName": " "},
	} {
		verifier, _ := pkcePair("a")
		all := map[string]string{"appCode": challenge, "appVerifier": verifier, "deviceName": "Example phone"}
		for k, v := range body {
			all[k] = v
		}
		if w := x.do(t, http.MethodPost, "/logs/api/v1/auth/mobile/exchange", all, nil); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, w.Code, w.Body)
		}
	}
}

func TestOIDCCallbackRefusals(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	for name, change := range map[string]func(q url.Values){
		"provider error": func(q url.Values) { q.Set("error", "server_error") },
		"no code":        func(q url.Values) { q.Del("code") },
	} {
		f := x.begin(t, "", nil)
		u, err := url.Parse(f.callback)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		change(q)
		u.RawQuery = q.Encode()
		f.callback = u.String()
		x.finish(t, f, []*http.Cookie{f.cookie})
		t.Run(name, func(t *testing.T) { refused(t, f, "sign_in_failed") })
	}
	ctx := context.Background()
	if _, err := x.oidc.Finish(ctx, identity.Callback{State: strings.Repeat("s", 513)}); !errors.Is(err, identity.ErrOIDCState) {
		t.Errorf("a long state = %v", err)
	}

	// A disabled user stays out, on the web and with an app code.
	user := x.signedIn(t, x.oidcSignIn(t, ""))
	verifier, challenge := pkcePair("a")
	code := x.mobileCode(t, challenge)
	off := true
	if _, err := x.store.Users().Update(ctx, user.Id, store.UserPatch{Disabled: &off}); err != nil {
		t.Fatal(err)
	}
	if w := x.exchange(t, code, verifier); w.Code != http.StatusUnauthorized {
		t.Errorf("a disabled user's app code = %d", w.Code)
	}
	refused(t, x.oidcSignIn(t, ""), "sign_in_failed")
}

func TestOIDCAccountsFromClaims(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true, roleMap: map[string]string{"admins": store.RoleAdmin}})
	// One group sent as text, not as a list.
	x.idp.Mutate(func(c map[string]any) { c["groups"] = "admins" })
	x.idp.SignInAs(newcomer(1))
	boss := x.signedIn(t, x.oidcSignIn(t, ""))
	if boss.Role != "admin" {
		t.Errorf("role from one group = %s", boss.Role)
	}
	// The last administrator is not demoted by the provider.
	ctx := context.Background()
	users, err := x.store.Users().List(ctx, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	off := true
	for _, u := range users {
		if u.Username == adminName {
			if _, err := x.store.Users().Update(ctx, u.ID, store.UserPatch{Disabled: &off}); err != nil {
				t.Fatal(err)
			}
		}
	}
	x.idp.Mutate(nil)
	refused(t, x.oidcSignIn(t, ""), "sign_in_failed")

	x.idp.SignInAs(oidctest.User{Subject: "sub-nameless"})
	if u := x.signedIn(t, x.oidcSignIn(t, "")); !strings.HasPrefix(u.Username, "oidc-") {
		t.Errorf("user without a name = %q", u.Username)
	}
	x.idp.SignInAs(oidctest.User{Subject: "sub-long", PreferredUsername: strings.Repeat("é", 500)})
	if u := x.signedIn(t, x.oidcSignIn(t, "")); len([]rune(u.Username)) != identity.MaxUsernameLen {
		t.Errorf("a long name became %d characters", len([]rune(u.Username)))
	}
}

// TestOIDCLinkTwice links the same provider account again, and links one
// for a user who is deleted meanwhile.
func TestOIDCLinkTwice(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{})
	x.idp.SignInAs(alice)
	admin := x.signIn(t, adminName, adminPassword)
	for range 2 {
		f := x.begin(t, "intent=link", admin)
		if w := x.finish(t, f, append([]*http.Cookie{f.cookie}, admin...)); w.Code != http.StatusFound || strings.Contains(w.Header().Get("Location"), "error") {
			t.Fatalf("link = %d %s", w.Code, w.Header().Get("Location"))
		}
	}
	x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	x.idp.SignInAs(newcomer(1))
	f := x.begin(t, "intent=link", viewer)
	if err := x.store.Users().Delete(context.Background(), x.current(t, viewer[0]).User.Id); err != nil {
		t.Fatal(err)
	}
	if w := x.finish(t, f, []*http.Cookie{f.cookie}); sessionCookie(w) != nil || !strings.Contains(w.Header().Get("Location"), "oidc_error=") {
		t.Errorf("link for a deleted user = %d %s", w.Code, w.Header().Get("Location"))
	}
}

// TestOIDCRateLimitAndRun checks the options NewOIDC refuses, the limit on
// attempts, and that Run finds the provider or keeps trying.
func TestOIDCRateLimitAndRun(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{})
	st := x.store
	svc, err := identity.NewService(identity.ServiceOptions{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	opts := func() identity.OIDCOptions {
		return identity.OIDCOptions{Config: identity.OIDCConfig{Issuer: x.idp.URL, ClientID: oidcClientID, RedirectURL: publicURL + "/cb"},
			Store: st.OIDC(), Users: st.Users(), Sessions: svc.Sessions, HTTPClient: x.idp.Client(), Audit: svc.Audit}
	}
	for name, change := range map[string]func(o *identity.OIDCOptions){
		"no store":     func(o *identity.OIDCOptions) { o.Store = nil },
		"no issuer":    func(o *identity.OIDCOptions) { o.Config.Issuer = "" },
		"unknown role": func(o *identity.OIDCOptions) { o.Config.RoleMap = map[string]string{"g": "synthetic"} },
	} {
		o := opts()
		change(&o)
		if _, err := identity.NewOIDC(o); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	o := opts()
	o.ClientLimit = identity.Limit{Burst: 1, Every: time.Hour}
	p, err := identity.NewOIDC(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if u, err := p.SignOutURL(ctx, "synthetic"); u != "" || err != nil {
		t.Errorf("sign-out before discovery = %q, %v", u, err)
	}
	if _, err := p.Start(ctx, identity.StartRequest{Client: "c", Kind: store.OIDCClientWeb}); !errors.Is(err, identity.ErrOIDCUnavailable) {
		t.Errorf("start before discovery = %v", err)
	}
	var limited *identity.RateLimitError
	if _, err := p.Start(ctx, identity.StartRequest{Client: "c"}); !errors.As(err, &limited) || limited.RetryAfter <= 0 {
		t.Errorf("second start = %v", err)
	}
	if _, err := p.Finish(ctx, identity.Callback{Client: "c"}); !errors.As(err, &limited) {
		t.Errorf("callback past the limit = %v", err)
	}
	if _, err := p.Exchange(ctx, identity.AppExchange{Client: "c"}); !errors.As(err, &limited) || !strings.Contains(err.Error(), "retry in") {
		t.Errorf("exchange past the limit = %v", err)
	}

	run, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); p.Run(run) }()
	for deadline := time.Now().Add(10 * time.Second); !p.Available(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the provider was never found")
		}
	}
	stop()
	<-ended

	// With the provider down, Run tries again until it is told to stop.
	o = opts()
	o.Config.Issuer, o.RetryMin = "http://127.0.0.1:9", time.Millisecond
	down, err := identity.NewOIDC(o)
	if err != nil {
		t.Fatal(err)
	}
	run, stop = context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	down.Run(run)
	if down.Available() {
		t.Error("a stopped provider is available")
	}
}

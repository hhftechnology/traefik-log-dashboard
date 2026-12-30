package identity_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

var errHasher = errors.New("no random numbers")

// brokenHasher can check a password but not hash a new one.
type brokenHasher struct{ identity.PasswordHasher }

func (brokenHasher) Hash(string) (string, error) { return "", errHasher }

func TestNewPasswordNotHashed(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	users := f.in.store.Users()
	acc := identity.NewAccounts(identity.AccountsOptions{Users: users, Hasher: brokenHasher{fastHasher}})
	if _, err := acc.Create(ctx, identity.NewAccount{Username: "synthetic-new", Password: factorPassword, Role: store.RoleViewer}); !errors.Is(err, errHasher) {
		t.Errorf("create = %v", err)
	}
	next := "synthetic-password-0006"
	if _, err := acc.Update(ctx, f.userID, identity.AccountPatch{Password: &next}); !errors.Is(err, errHasher) {
		t.Errorf("update = %v", err)
	}
	if _, _, err := acc.ResetPassword(ctx, factorUser); !errors.Is(err, errHasher) {
		t.Errorf("reset = %v", err)
	}
	if _, err := f.signIn(ctx, clientA, "", ""); err != nil {
		t.Errorf("the old password after the failed changes = %v", err)
	}
	if _, err := identity.NewLogin(identity.LoginOptions{Users: users, Sessions: session.New(session.Options{Store: f.in.store.Sessions()}),
		Hasher: brokenHasher{fastHasher}}); !errors.Is(err, errHasher) {
		t.Errorf("sign-in without a working hasher = %v", err)
	}
	if _, err := identity.NewService(identity.ServiceOptions{Store: f.in.store, Hasher: brokenHasher{fastHasher}}); !errors.Is(err, errHasher) {
		t.Errorf("service without a working hasher = %v", err)
	}
}

func TestServicesNeedAStore(t *testing.T) {
	if _, err := identity.NewLogin(identity.LoginOptions{}); err == nil {
		t.Error("sign-in without users was built")
	}
	if _, err := identity.NewService(identity.ServiceOptions{}); err == nil {
		t.Error("the service without a store was built")
	}
	if _, err := identity.NewSetup(context.Background(), identity.SetupOptions{}); err == nil {
		t.Error("setup without a store was built")
	}
}

// TestSignInLimits checks each limit of sign-in and password changes, and
// that every one says how long to wait.
func TestSignInLimits(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	open, one := identity.Limit{Burst: wideOpen, Every: time.Millisecond}, identity.Limit{Burst: 1, Every: time.Hour}
	for name, limits := range map[string][2]identity.Limit{"client": {one, open}, "account": {open, one}} {
		build := func() *identity.Login {
			l, err := identity.NewLogin(identity.LoginOptions{Users: f.in.store.Users(), Hasher: fastHasher,
				Sessions: session.New(session.Options{Store: f.in.store.Sessions()}), ClientLimit: limits[0], AccountLimit: limits[1]})
			if err != nil {
				t.Fatal(err)
			}
			return l
		}
		var limited *identity.RateLimitError
		l := build()
		a := identity.SignInAttempt{Client: clientA, Username: factorUser, Password: factorPassword}
		if _, err := l.SignIn(ctx, a); err != nil {
			t.Fatalf("%s: first sign-in = %v", name, err)
		}
		if _, err := l.SignIn(ctx, a); !errors.As(err, &limited) || limited.RetryAfter <= 0 {
			t.Errorf("%s: second sign-in = %v", name, err)
		}
		l, limited = build(), nil
		if err := l.ChangePassword(ctx, f.userID, "", clientA, wrongPassword, factorPassword); err == nil || errors.As(err, &limited) {
			t.Errorf("%s: change with a wrong password = %v", name, err)
		}
		limited = nil
		if err := l.ChangePassword(ctx, f.userID, "", clientA, factorPassword, factorPassword); !errors.As(err, &limited) {
			t.Errorf("%s: second change = %v", name, err)
		}
	}
}

// TestManyClients checks that callers past the table's size share one
// bucket, and that quiet callers make room again.
func TestManyClients(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l, err := identity.NewSetup(ctx, identity.SetupOptions{Store: f.in.store.Setup(), StateDir: t.TempDir(), Hasher: fastHasher,
		ClientLimit: identity.Limit{Burst: 1, Every: time.Minute}, GlobalLimit: identity.Limit{Burst: wideOpen, Every: time.Nanosecond},
		Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	attempt := func(client string) bool {
		_, err := l.Complete(ctx, identity.Attempt{Client: client, Token: "synthetic-wrong-token"})
		var limited *identity.RateLimitError
		return errors.As(err, &limited)
	}
	for i := range 4096 {
		if attempt(fmt.Sprintf("client-%d", i)) {
			t.Fatalf("client %d was limited at its first attempt", i)
		}
	}
	if attempt("late-1") {
		t.Error("the first late client was limited")
	}
	if !attempt("late-2") {
		t.Error("the second late client does not share the late bucket")
	}
	now = now.Add(time.Hour)
	if attempt("later-1") || attempt("later-2") {
		t.Error("clients are still limited after the others went quiet")
	}
}

func TestDamagedPasswordHash(t *testing.T) {
	good, err := fastHasher.Hash(factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	p := strings.Split(good, "$")
	for part, change := range map[int]string{2: "v=1", 3: "m=0,t=0,p=0", 4: "!", 5: "!"} {
		bad := append([]string(nil), p...)
		bad[part] = change
		if ok, err := fastHasher.Verify(factorPassword, strings.Join(bad, "$")); ok || err == nil {
			t.Errorf("hash with part %d %q = %v, %v", part, change, ok, err)
		}
	}
}

func TestSecretKeyUnreadable(t *testing.T) {
	if _, err := identity.LoadSecretKey(identity.SecretKeySource{}); !errors.Is(err, identity.ErrNoSecretKey) {
		t.Errorf("no source = %v", err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, identity.SecretKeyFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.LoadSecretKey(identity.SecretKeySource{StateDir: dir, MayGenerate: true}); err == nil {
		t.Error("a directory was read as the key")
	}
	gone := filepath.Join(t.TempDir(), "missing")
	if _, err := identity.LoadSecretKey(identity.SecretKeySource{StateDir: gone, MayGenerate: true}); err == nil || strings.Contains(err.Error(), gone) {
		t.Errorf("no state directory = %v", err)
	}
	f := newFactorSite(t)
	for _, text := range []string{"!", "c2hvcnQ"} {
		if _, err := f.key.Open(text, f.userID); err == nil {
			t.Errorf("secret %q opened", text)
		}
	}
}

func TestSetupTokenFileUnusable(t *testing.T) {
	ctx := context.Background()
	in := newInstall(t, installOptions{})
	dir := t.TempDir()
	path := filepath.Join(dir, identity.TokenFileName)
	start := func(stateDir string) error {
		_, err := identity.NewSetup(ctx, identity.SetupOptions{Store: in.store.Setup(), StateDir: stateDir})
		return err
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := start(dir); err == nil {
		t.Error("a directory was used as the token file")
	}
	if err := start(filepath.Join(dir, "missing")); err == nil {
		t.Error("a token was written to a missing directory")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("synthetic", 4)
	if err := os.WriteFile(path, []byte(token), 0o644); err != nil { //nolint:gosec // the wide mode is what is tested
		t.Fatal(err)
	}
	if err := start(dir); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("token file = %v, %v; want mode 0600", fi.Mode(), err)
	}
	if err := in.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := start(dir); err == nil {
		t.Error("setup started without its store")
	}
}

// TestSecondFactorWithoutOne checks the operations on an account that has
// no authenticator.
func TestSecondFactorWithoutOne(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, "123456"); !errors.Is(err, identity.ErrNoEnrollment) {
		t.Errorf("confirm = %v", err)
	}
	if err := f.login.DisableTOTP(ctx, f.userID, clientA, factorPassword, "123456", ""); !errors.Is(err, identity.ErrNoEnrollment) {
		t.Errorf("disable = %v", err)
	}
	if _, err := f.login.RegenerateRecoveryCodes(ctx, f.userID, clientA, "123456"); !errors.Is(err, identity.ErrNoEnrollment) {
		t.Errorf("new recovery codes = %v", err)
	}
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Client: clientA}); !errors.Is(err, identity.ErrChallengeInvalid) {
		t.Errorf("second step without a challenge = %v", err)
	}
	for _, code := range []string{"text", "00000-00000"} {
		f.enroll(t)
		if _, err := f.signIn(ctx, clientA, "", code); !errors.Is(err, identity.ErrSecondFactorFailed) {
			t.Errorf("recovery code %q = %v", code, err)
		}
		if err := f.login.ResetSecondFactor(ctx, f.userID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.in.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := identity.SecretKeyReadiness(f.in.store.SecondFactors(), f.key, true)(ctx); err == nil {
		t.Error("ready without the store")
	}
}

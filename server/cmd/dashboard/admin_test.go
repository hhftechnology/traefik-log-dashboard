package main

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

var newPasswordLine = regexp.MustCompile(`(?m)^New password, shown only this once: (\S+)$`)

// TestAdminResetPasswordCommand resets the first administrator's
// password from the installation, as someone who lost it would: the new
// password is printed once, signs in, and the old password and every
// earlier session stop working.
func TestAdminResetPasswordCommand(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	log, _ := newLog()
	st, err := openState(ctx, options(data), func(string, httpapi.CheckFunc) {}, log)
	if err != nil || st == nil {
		t.Fatalf("openState: %v", err)
	}
	s := openSQLiteStore(t, ctx, st, func(string, httpapi.CheckFunc) {}, log)
	t.Cleanup(func() { _ = s.Close() })
	hasher := identity.NewArgon2id()
	hash, err := hasher.Hash("synthetic-password-0001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Setup().Complete(ctx, store.NewAdmin{Username: "synthetic-admin", PasswordHash: hash}); err != nil {
		t.Fatal(err)
	}
	sessions := session.New(session.Options{Store: s.Sessions()})
	login, err := identity.NewLogin(identity.LoginOptions{Users: s.Users(), Sessions: sessions, Hasher: hasher})
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(password string) (identity.SignedIn, error) {
		return login.SignIn(ctx, identity.SignInAttempt{Client: "192.0.2.0/24", Username: "synthetic-admin", Password: password})
	}
	before, err := signIn("synthetic-password-0001")
	if err != nil {
		t.Fatal(err)
	}

	c := cli{t: t, env: map[string]string{"DASHBOARD_DATA_DIR": data}}
	for _, args := range [][]string{{"admin"}, {"admin", "reset-password"}, {"admin", "reset-password", "--user"}, {"admin", "drop"}} {
		if code, _, stderr := c.run(args...); code != 2 || !strings.Contains(stderr, "usage:") {
			t.Fatalf("%v: exit %d, stderr %q", args, code, stderr)
		}
	}
	if code, _, stderr := c.run("admin", "reset-password", "--user", "synthetic-nobody"); code != 1 || !strings.Contains(stderr, "no user") {
		t.Fatalf("unknown user: exit %d, stderr %q", code, stderr)
	}
	code, stdout, stderr := c.run("admin", "reset-password", "--user", "synthetic-admin")
	if code != 0 {
		t.Fatalf("reset: exit %d, stderr %q", code, stderr)
	}
	m := newPasswordLine.FindStringSubmatch(stdout)
	if m == nil || strings.Count(stdout, m[1]) != 1 || identity.CheckPassword(m[1], false) != nil {
		t.Fatalf("stdout does not show one new password that meets the policy:\n%s", stdout)
	}

	if _, _, err := sessions.Resolve(ctx, before.Secret); err == nil {
		t.Fatal("a session from before the reset still works")
	}
	if _, err := signIn("synthetic-password-0001"); err == nil {
		t.Fatal("the old password still signs in")
	}
	if _, err := signIn(m[1]); err != nil {
		t.Fatalf("the new password does not sign in: %v", err)
	}
}

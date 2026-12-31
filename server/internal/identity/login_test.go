package identity_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func TestPasswordRehashOnParamChange(t *testing.T) {
	ctx := context.Background()
	in := newInstall(t, installOptions{})
	users := in.store.Users()
	// A hash made with weaker settings than the server's own.
	old := identity.Argon2id{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	enc, err := old.Hash("synthetic-password-0002")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.Create(ctx, store.NewUser{Username: "synthetic-viewer", Role: store.RoleViewer, PasswordHash: enc}); err != nil {
		t.Fatal(err)
	}
	login, err := identity.NewLogin(identity.LoginOptions{Users: users, Sessions: session.New(session.Options{Store: in.store.Sessions()})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := login.SignIn(ctx, identity.SignInAttempt{Client: "192.0.2.0/24", Username: "synthetic-viewer", Password: "synthetic-password-0002"}); err != nil {
		t.Fatal(err)
	}
	c, err := users.Credential(ctx, "synthetic-viewer")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.PasswordHash, "$argon2id$v=19$m=19456,t=2,p=1$") || c.PasswordHash == enc {
		t.Fatalf("hash after sign-in = %q, want the current settings", c.PasswordHash)
	}
	if c.User.LastSignInAt == nil {
		t.Fatal("last sign-in not recorded")
	}
	// The rehashed password still signs in; nothing else changed.
	if _, err := login.SignIn(ctx, identity.SignInAttempt{Client: "192.0.2.0/24", Username: "synthetic-viewer", Password: "synthetic-password-0002"}); err != nil {
		t.Fatal(err)
	}
	if again, _ := users.Credential(ctx, "synthetic-viewer"); again.PasswordHash != c.PasswordHash {
		t.Fatal("a current hash was rehashed")
	}
}

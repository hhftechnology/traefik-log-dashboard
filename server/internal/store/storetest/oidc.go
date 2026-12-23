package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

const testIssuer = "https://idp.example.test"

// testOIDCIdentities checks bindings by issuer and subject: one user per
// pair, a username or pair taken twice is a conflict, and deleting the
// user removes its bindings.
func testOIDCIdentities(t *testing.T, s store.Store) {
	ctx := context.Background()
	o := s.OIDC()
	isErr(t, store.ErrInvalid)(o.CreateUserWithIdentity(ctx, store.NewUser{Username: "x", Role: store.RoleViewer, PasswordHash: "!"}, "", "sub"))
	noIdentity(t, o, testIssuer, "sub-1")

	u := must(o.CreateUserWithIdentity(ctx, store.NewUser{Username: "alice", Role: store.RoleViewer, PasswordHash: "!"}, testIssuer, "sub-1"))(t)
	id, got, err := o.Identity(ctx, testIssuer, "sub-1")
	ok(t, err)
	if id.UserID != u.ID || got.ID != u.ID || got.Username != "alice" || id.LastSignInAt != nil {
		t.Fatalf("identity = %+v, user = %+v", id, got)
	}
	// The same subject at another issuer is another account.
	noIdentity(t, o, "https://other.example.test", "sub-1")
	// A second user for a bound pair, or with a taken username, creates
	// nothing.
	isErr(t, store.ErrConflict)(o.CreateUserWithIdentity(ctx, store.NewUser{Username: "alice2", Role: store.RoleViewer, PasswordHash: "!"}, testIssuer, "sub-1"))
	isErr(t, store.ErrNotFound)(s.Users().Credential(ctx, "alice2"))
	isErr(t, store.ErrConflict)(o.CreateUserWithIdentity(ctx, store.NewUser{Username: "alice", Role: store.RoleViewer, PasswordHash: "!"}, testIssuer, "sub-2"))
	noIdentity(t, o, testIssuer, "sub-2")

	local := must(s.Users().Create(ctx, store.NewUser{Username: "bob", Role: store.RoleOperator, PasswordHash: "hash-b"}))(t)
	must(o.Link(ctx, local.ID, testIssuer, "sub-2"))(t)
	isErr(t, store.ErrConflict)(o.Link(ctx, local.ID, testIssuer, "sub-2"))
	isErr(t, store.ErrConflict)(o.Link(ctx, u.ID, testIssuer, "sub-2"))
	isErr(t, store.ErrNotFound)(o.Link(ctx, "usr_missing", testIssuer, "sub-3"))
	if list := must(o.Identities(ctx, local.ID))(t); len(list) != 1 || list[0].Subject != "sub-2" {
		t.Fatalf("identities = %+v", list)
	}

	at := time.Date(2026, 12, 23, 8, 0, 0, 123456789, time.UTC)
	ok(t, o.RecordSignIn(ctx, testIssuer, "sub-2", at))
	id, got, err = o.Identity(ctx, testIssuer, "sub-2")
	ok(t, err)
	want := at.Truncate(time.Microsecond)
	if id.LastSignInAt == nil || !id.LastSignInAt.Equal(want) || got.LastSignInAt == nil || !got.LastSignInAt.Equal(want) {
		t.Fatalf("after sign-in identity = %+v, user = %+v", id, got)
	}
	if err := o.RecordSignIn(ctx, testIssuer, "sub-missing", at); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sign-in of an unbound subject = %v", err)
	}

	ok(t, s.Users().Delete(ctx, local.ID))
	noIdentity(t, o, testIssuer, "sub-2")
	if list := must(o.Identities(ctx, local.ID))(t); len(list) != 0 {
		t.Fatalf("identities of a deleted user = %+v", list)
	}
}

// testOIDCPendingOnce checks that a pending sign-in is taken once, even
// by concurrent callbacks, that an expired one is never returned and that
// Prune removes expired state.
func testOIDCPendingOnce(t *testing.T, s store.Store) {
	ctx := context.Background()
	o := s.OIDC()
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	p := store.OIDCPending{
		StateHash: idHash("state-1"), BindingHash: idHash("binding-1"), Nonce: "nonce-1", PKCEVerifier: "verifier-1",
		ReturnTo: "/logs/", ClientKind: store.OIDCClientMobile, AppChallenge: "challenge-1",
		AppRedirect: "https://app.example.test/cb", AppState: "app-state", LinkUserID: "usr_1",
		CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
	}
	bad := p
	bad.ClientKind = "desktop"
	if err := o.CreatePending(ctx, bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown client kind = %v", err)
	}
	ok(t, o.CreatePending(ctx, p))
	if err := o.CreatePending(ctx, p); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second pending with one state = %v", err)
	}

	const racers = 8
	var wg sync.WaitGroup
	results := make(chan error, racers)
	start := make(chan struct{})
	for range racers {
		wg.Go(func() {
			<-start
			got, err := o.TakePending(ctx, p.StateHash, now.Add(time.Minute))
			if err == nil && got != p {
				err = errors.New("took a different record")
			}
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	won := 0
	for err := range results {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, store.ErrNotFound):
			t.Fatalf("take = %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d callbacks took the one pending sign-in", won)
	}

	web := store.OIDCPending{StateHash: idHash("state-2"), BindingHash: idHash("binding-2"), Nonce: "n", PKCEVerifier: "v",
		ReturnTo: "/", ClientKind: store.OIDCClientWeb, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	ok(t, o.CreatePending(ctx, web))
	isErr(t, store.ErrNotFound)(o.TakePending(ctx, web.StateHash, now.Add(10*time.Minute)))
	isErr(t, store.ErrNotFound)(o.TakePending(ctx, web.StateHash, now))

	for i, st := range []string{"state-3", "state-4"} {
		ok(t, o.CreatePending(ctx, store.OIDCPending{StateHash: idHash(st), BindingHash: idHash("b"), Nonce: "n",
			PKCEVerifier: "v", ClientKind: store.OIDCClientWeb, CreatedAt: now, ExpiresAt: now.Add(time.Duration(i+1) * time.Minute)}))
	}
	if n := must(o.Prune(ctx, now.Add(90*time.Second)))(t); n != 1 {
		t.Fatalf("pruned %d, want 1", n)
	}
	isErr(t, store.ErrNotFound)(o.TakePending(ctx, idHash("state-3"), now))
	must(o.TakePending(ctx, idHash("state-4"), now))(t)
}

// testOIDCAppCodes checks the mobile app codes: single use, bound to
// their user, gone with it, and expired after their time.
func testOIDCAppCodes(t *testing.T, s store.Store) {
	ctx := context.Background()
	o := s.OIDC()
	u := must(s.Users().Create(ctx, store.NewUser{Username: "carol", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	c := store.OIDCAppCode{CodeHash: idHash("code-1"), UserID: u.ID, AppChallenge: "challenge", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	if err := o.CreateAppCode(ctx, store.OIDCAppCode{CodeHash: "short", UserID: u.ID, AppChallenge: "c", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("short hash = %v", err)
	}
	if err := o.CreateAppCode(ctx, store.OIDCAppCode{CodeHash: idHash("x"), UserID: "usr_missing", AppChallenge: "c", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("code for a missing user = %v", err)
	}
	ok(t, o.CreateAppCode(ctx, c))
	got := must(o.TakeAppCode(ctx, c.CodeHash, now.Add(30*time.Second)))(t)
	if got != c {
		t.Fatalf("app code = %+v, want %+v", got, c)
	}
	isErr(t, store.ErrNotFound)(o.TakeAppCode(ctx, c.CodeHash, now.Add(30*time.Second)))

	late := c
	late.CodeHash = idHash("code-2")
	ok(t, o.CreateAppCode(ctx, late))
	isErr(t, store.ErrNotFound)(o.TakeAppCode(ctx, late.CodeHash, now.Add(time.Minute)))

	gone := c
	gone.CodeHash = idHash("code-3")
	ok(t, o.CreateAppCode(ctx, gone))
	ok(t, s.Users().Delete(ctx, u.ID))
	isErr(t, store.ErrNotFound)(o.TakeAppCode(ctx, gone.CodeHash, now))
}

func noIdentity(t *testing.T, o store.OIDC, issuer, subject string) {
	t.Helper()
	if _, _, err := o.Identity(context.Background(), issuer, subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("identity %s %s: err = %v, want not found", issuer, subject, err)
	}
}

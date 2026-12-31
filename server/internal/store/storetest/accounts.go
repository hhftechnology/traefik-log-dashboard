package storetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func strp(s string) *string { return &s }
func boolp(b bool) *bool    { return &b }

// idHash is the hex SHA-256 a session secret is stored as.
func idHash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func testUsersCRUD(t *testing.T, s store.Store) {
	ctx := context.Background()
	us := s.Users()
	isErr(t, store.ErrInvalid)(us.Create(ctx, store.NewUser{Username: " ", Role: store.RoleViewer, PasswordHash: "h"}))
	isErr(t, store.ErrInvalid)(us.Create(ctx, store.NewUser{Username: "x", Role: "root", PasswordHash: "h"}))
	isErr(t, store.ErrInvalid)(us.Create(ctx, store.NewUser{Username: "x", Role: store.RoleViewer}))

	admin := must(us.Create(ctx, store.NewUser{Username: "admin", Role: store.RoleAdmin, PasswordHash: "hash-a"}))(t)
	viewer := must(us.Create(ctx, store.NewUser{Username: "carol", DisplayName: strp("Carol"), Role: store.RoleViewer, PasswordHash: "hash-c"}))(t)
	isErr(t, store.ErrConflict)(us.Create(ctx, store.NewUser{Username: "carol", Role: store.RoleViewer, PasswordHash: "h"}))
	if viewer.Disabled || viewer.LastSignInAt != nil || viewer.DisplayName == nil || *viewer.DisplayName != "Carol" ||
		!viewer.UpdatedAt.Equal(viewer.CreatedAt) || !viewer.PasswordChangedAt.Equal(viewer.CreatedAt) {
		t.Fatalf("new user = %+v", viewer)
	}
	if got := must(us.Get(ctx, viewer.ID))(t); !sameUser(got, viewer) {
		t.Fatalf("get = %+v, want %+v", got, viewer)
	}
	isErr(t, store.ErrNotFound)(us.Get(ctx, "usr_missing"))
	c := must(us.Credential(ctx, "carol"))(t)
	if c.User.ID != viewer.ID || c.PasswordHash != "hash-c" {
		t.Fatalf("credential = %+v", c)
	}
	if c := must(us.CredentialByID(ctx, admin.ID))(t); c.User.Username != "admin" || c.PasswordHash != "hash-a" {
		t.Fatalf("credential by ID = %+v", c)
	}
	isErr(t, store.ErrNotFound)(us.Credential(ctx, "nobody"))

	must(us.Create(ctx, store.NewUser{Username: "bob", Role: store.RoleOperator, PasswordHash: "hash-b"}))(t)
	page := must(us.List(ctx, "", 2))(t)
	if len(page) != 2 || page[0].Username != "admin" || page[1].Username != "bob" {
		t.Fatalf("first page = %v", usernames(page))
	}
	page = must(us.List(ctx, "bob", 2))(t)
	if len(page) != 1 || page[0].Username != "carol" {
		t.Fatalf("second page = %v", usernames(page))
	}

	at := time.Date(2026, 12, 2, 8, 0, 0, 123456789, time.UTC)
	ok(t, us.RecordSignIn(ctx, viewer.ID, at, ""))
	ok(t, us.RecordSignIn(ctx, admin.ID, at, "hash-a2"))
	isErr(t, store.ErrNotFound)(nil, us.RecordSignIn(ctx, "usr_missing", at, ""))
	if u := must(us.Get(ctx, viewer.ID))(t); u.LastSignInAt == nil || !u.LastSignInAt.Equal(at.Truncate(time.Microsecond)) {
		t.Fatalf("last sign-in = %v", u.LastSignInAt)
	}
	if c := must(us.Credential(ctx, "admin"))(t); c.PasswordHash != "hash-a2" || !c.User.PasswordChangedAt.Equal(admin.PasswordChangedAt) {
		t.Fatalf("rehash changed more than the hash: %+v", c)
	}

	u := must(us.Update(ctx, viewer.ID, store.UserPatch{SetDisplayName: true, Role: strp(store.RoleOperator)}))(t)
	if u.DisplayName != nil || u.Role != store.RoleOperator || u.UpdatedAt.Before(viewer.UpdatedAt) {
		t.Fatalf("updated = %+v", u)
	}
	u = must(us.Update(ctx, viewer.ID, store.UserPatch{Disabled: boolp(true), PasswordHash: strp("hash-c2")}))(t)
	if !u.Disabled || u.PasswordChangedAt.Before(viewer.PasswordChangedAt) {
		t.Fatalf("disabled = %+v", u)
	}
	if c := must(us.Credential(ctx, "carol"))(t); c.PasswordHash != "hash-c2" {
		t.Fatalf("new hash not stored: %q", c.PasswordHash)
	}
	isErr(t, store.ErrInvalid)(us.Update(ctx, viewer.ID, store.UserPatch{Role: strp("root")}))
	isErr(t, store.ErrNotFound)(us.Update(ctx, "usr_missing", store.UserPatch{Disabled: boolp(true)}))

	// admin is the only enabled administrator.
	isErr(t, store.ErrConflict)(us.Update(ctx, admin.ID, store.UserPatch{Role: strp(store.RoleViewer)}))
	isErr(t, store.ErrConflict)(us.Update(ctx, admin.ID, store.UserPatch{Disabled: boolp(true)}))
	isErr(t, store.ErrConflict)(nil, us.Delete(ctx, admin.ID))
	if got := must(us.Get(ctx, admin.ID))(t); got.Role != store.RoleAdmin || got.Disabled {
		t.Fatalf("refused change applied: %+v", got)
	}
	// With a second enabled administrator either one may go.
	must(us.Update(ctx, viewer.ID, store.UserPatch{Role: strp(store.RoleAdmin), Disabled: boolp(false)}))(t)
	must(us.Update(ctx, admin.ID, store.UserPatch{Role: strp(store.RoleViewer)}))(t)
	isErr(t, store.ErrConflict)(nil, us.Delete(ctx, viewer.ID))
	ok(t, us.Delete(ctx, admin.ID))
	isErr(t, store.ErrNotFound)(nil, us.Delete(ctx, admin.ID))
	isErr(t, store.ErrNotFound)(us.Get(ctx, admin.ID))
}

func testSessionsLifecycle(t *testing.T, s store.Store) {
	ctx := context.Background()
	us, ss := s.Users(), s.Sessions()
	admin := must(us.Create(ctx, store.NewUser{Username: "admin", Role: store.RoleAdmin, PasswordHash: "h"}))(t)
	other := must(us.Create(ctx, store.NewUser{Username: "dave", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	newSession := func(secret, userID string, created time.Time) store.Session {
		return must(ss.Create(ctx, store.NewSession{
			IDHash: idHash(secret), UserID: userID, CreatedAt: created,
			IdleExpiresAt: created.Add(12 * time.Hour), AbsoluteExpiresAt: created.Add(30 * 24 * time.Hour),
			IPPrefix: "192.0.2.0/24", UserAgent: "synthetic-agent/1.0",
		}))(t)
	}
	isErr(t, store.ErrInvalid)(ss.Create(ctx, store.NewSession{IDHash: "short", UserID: admin.ID, CreatedAt: t0,
		IdleExpiresAt: t0.Add(time.Hour), AbsoluteExpiresAt: t0.Add(2 * time.Hour)}))
	isErr(t, store.ErrNotFound)(ss.Create(ctx, store.NewSession{IDHash: idHash("x"), UserID: "usr_missing", CreatedAt: t0,
		IdleExpiresAt: t0.Add(time.Hour), AbsoluteExpiresAt: t0.Add(2 * time.Hour)}))

	a1 := newSession("secret-a1", admin.ID, t0)
	a2 := newSession("secret-a2", admin.ID, t0.Add(time.Minute))
	newSession("secret-d1", other.ID, t0)
	if a1.ID == "" || a1.ID == a2.ID || a1.Kind != store.SessionWeb || !a1.LastSeenAt.Equal(t0) || !a1.Live(t0) {
		t.Fatalf("session = %+v", a1)
	}
	isErr(t, store.ErrConflict)(ss.Create(ctx, store.NewSession{IDHash: idHash("secret-a1"), UserID: admin.ID, CreatedAt: t0,
		IdleExpiresAt: t0.Add(time.Hour), AbsoluteExpiresAt: t0.Add(2 * time.Hour)}))

	got, u := mustLookup(t, ss, "secret-a1")
	if got.ID != a1.ID || got.UserID != admin.ID || u.Username != "admin" || got.IPPrefix != "192.0.2.0/24" ||
		got.UserAgent != "synthetic-agent/1.0" || got.RevokedAt != nil {
		t.Fatalf("lookup = %+v %+v", got, u)
	}
	_, _, err := ss.Lookup(ctx, idHash("not-a-secret"))
	isErr(t, store.ErrNotFound)(nil, err)

	seen := t0.Add(5 * time.Minute)
	ok(t, ss.Touch(ctx, a1.ID, seen, seen.Add(12*time.Hour)))
	if got, _ := mustLookup(t, ss, "secret-a1"); !got.LastSeenAt.Equal(seen) || !got.IdleExpiresAt.Equal(seen.Add(12*time.Hour)) {
		t.Fatalf("touched = %+v", got)
	}
	if list := must(ss.List(ctx, admin.ID, seen))(t); len(list) != 2 || list[0].ID != a2.ID || list[1].ID != a1.ID {
		t.Fatalf("list = %v", sessionIDs(list))
	}
	// After a2's idle expiry only a1, used later, is live.
	if list := must(ss.List(ctx, admin.ID, t0.Add(12*time.Hour+2*time.Minute)))(t); len(list) != 1 || list[0].ID != a1.ID {
		t.Fatalf("list after idle expiry = %v", sessionIDs(list))
	}

	isErr(t, store.ErrNotFound)(nil, ss.Revoke(ctx, other.ID, a1.ID, seen))
	ok(t, ss.Revoke(ctx, admin.ID, a1.ID, seen))
	isErr(t, store.ErrNotFound)(nil, ss.Revoke(ctx, admin.ID, a1.ID, seen))
	isErr(t, store.ErrNotFound)(nil, ss.Touch(ctx, a1.ID, seen, seen.Add(time.Hour)))
	if got, _ := mustLookup(t, ss, "secret-a1"); got.RevokedAt == nil || got.Live(seen) {
		t.Fatalf("revoked session = %+v", got)
	}

	a3 := newSession("secret-a3", admin.ID, t0.Add(2*time.Minute))
	if n := must(ss.RevokeUser(ctx, admin.ID, a3.ID, seen))(t); n != 1 {
		t.Fatalf("revoked %d sessions, want 1 (a2)", n)
	}
	if list := must(ss.List(ctx, admin.ID, seen))(t); len(list) != 1 || list[0].ID != a3.ID {
		t.Fatalf("list after revoking others = %v", sessionIDs(list))
	}

	// A password change revokes the user's other sessions; disabling
	// revokes all of them.
	d2 := newSession("secret-d2", other.ID, t0.Add(time.Minute))
	must(us.Update(ctx, other.ID, store.UserPatch{PasswordHash: strp("h2"), KeepSessionID: d2.ID}))(t)
	if list := must(ss.List(ctx, other.ID, seen))(t); len(list) != 1 || list[0].ID != d2.ID {
		t.Fatalf("after password change = %v, want only %s", sessionIDs(list), d2.ID)
	}
	must(us.Update(ctx, other.ID, store.UserPatch{Disabled: boolp(true)}))(t)
	if list := must(ss.List(ctx, other.ID, seen))(t); len(list) != 0 {
		t.Fatalf("after disabling = %v, want none", sessionIDs(list))
	}
	if _, u := mustLookup(t, ss, "secret-d1"); !u.Disabled {
		t.Fatalf("lookup does not show the user disabled: %+v", u)
	}

	// a1 and a2 were revoked at seen; d1 and d2 by the user changes, at
	// the store's own clock, which is later. Nothing has expired by seen.
	if n := must(ss.Prune(ctx, seen.Add(time.Second)))(t); n != 2 {
		t.Fatalf("pruned %d, want a1 and a2", n)
	}
	if n := must(ss.Prune(ctx, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)))(t); n != 3 {
		t.Fatalf("pruned %d, want d1, d2 and the expired a3", n)
	}
	// Deleting a user takes its sessions with it.
	newSession("secret-b", other.ID, seen)
	ok(t, us.Delete(ctx, other.ID))
	_, _, err = ss.Lookup(ctx, idHash("secret-b"))
	isErr(t, store.ErrNotFound)(nil, err)
}

func mustLookup(t *testing.T, ss store.Sessions, secret string) (store.Session, store.User) {
	t.Helper()
	s, u, err := ss.Lookup(context.Background(), idHash(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s, u
}

func sameUser(a, b store.User) bool {
	return a.ID == b.ID && a.Username == b.Username && a.Role == b.Role && a.Disabled == b.Disabled &&
		a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt) && (a.DisplayName == nil) == (b.DisplayName == nil)
}

func usernames(us []store.User) []string {
	var out []string
	for _, u := range us {
		out = append(out, u.Username)
	}
	return out
}

func sessionIDs(ss []store.Session) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.ID)
	}
	return out
}

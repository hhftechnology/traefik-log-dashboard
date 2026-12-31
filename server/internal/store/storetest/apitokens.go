package storetest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func testAPITokensLifecycle(t *testing.T, s store.Store) {
	ctx := context.Background()
	us, ts := s.Users(), s.APITokens()
	owner := must(us.Create(ctx, store.NewUser{Username: "owner", Role: store.RoleOperator, PasswordHash: "h"}))(t)
	other := must(us.Create(ctx, store.NewUser{Username: "erin", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	must(us.Create(ctx, store.NewUser{Username: "admin", Role: store.RoleAdmin, PasswordHash: "h"}))(t)
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	newToken := func(id, userID, secret string, created time.Time, agents []string) store.APIToken {
		return must(ts.Create(ctx, store.NewAPIToken{
			ID: id, UserID: userID, Name: "synthetic-" + id, SecretHash: idHash(secret),
			Scopes: []string{"logs:read", "metrics:read"}, AgentIDs: agents,
			CreatedAt: created, ExpiresAt: created.Add(90 * 24 * time.Hour),
		}))(t)
	}
	isErr(t, store.ErrInvalid)(ts.Create(ctx, store.NewAPIToken{ID: "x", UserID: owner.ID, Name: "n",
		SecretHash: "short", Scopes: []string{"logs:read"}, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}))
	isErr(t, store.ErrInvalid)(ts.Create(ctx, store.NewAPIToken{ID: "x", UserID: owner.ID, Name: "n",
		SecretHash: idHash("s"), CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}))
	isErr(t, store.ErrInvalid)(ts.Create(ctx, store.NewAPIToken{ID: "x", UserID: owner.ID, Name: "n",
		SecretHash: idHash("s"), Scopes: []string{"logs:read"}, CreatedAt: t0, ExpiresAt: t0}))
	isErr(t, store.ErrNotFound)(ts.Create(ctx, store.NewAPIToken{ID: "x", UserID: "usr_missing", Name: "n",
		SecretHash: idHash("s"), Scopes: []string{"logs:read"}, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}))

	a := newToken("0123456789abcdef", owner.ID, "secret-a", t0, nil)
	b := newToken("1123456789abcdef", owner.ID, "secret-b", t0.Add(time.Minute), []string{"agt_one", "agt_two"})
	e := newToken("2123456789abcdef", other.ID, "secret-e", t0, []string{})
	isErr(t, store.ErrConflict)(ts.Create(ctx, store.NewAPIToken{ID: a.ID, UserID: owner.ID, Name: "dup",
		SecretHash: idHash("s"), Scopes: []string{"logs:read"}, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}))

	got, hash, u, err := ts.Lookup(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hash != idHash("secret-b") || u.ID != owner.ID || got.Name != "synthetic-"+b.ID ||
		!slices.Equal(got.Scopes, []string{"logs:read", "metrics:read"}) ||
		!slices.Equal(got.AgentIDs, []string{"agt_one", "agt_two"}) || !got.CreatedAt.Equal(t0.Add(time.Minute)) ||
		!got.ExpiresAt.Equal(b.ExpiresAt) || got.LastUsedAt != nil || got.RevokedAt != nil {
		t.Fatalf("lookup = %+v (hash %s)", got, hash)
	}
	// nil agents means every agent; an empty list means none.
	if got, _, _, _ := ts.Lookup(ctx, a.ID); got.AgentIDs != nil {
		t.Fatalf("unlimited token agents = %#v, want nil", got.AgentIDs)
	}
	if got, _, _, _ := ts.Lookup(ctx, e.ID); got.AgentIDs == nil || len(got.AgentIDs) != 0 {
		t.Fatalf("no-agent token agents = %#v, want empty", got.AgentIDs)
	}
	_, _, _, err = ts.Lookup(ctx, "ffffffffffffffff")
	isErr(t, store.ErrNotFound)(nil, err)

	used := t0.Add(5 * time.Minute)
	ok(t, ts.Touch(ctx, a.ID, used))
	if got, _, _, _ := ts.Lookup(ctx, a.ID); got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) {
		t.Fatalf("touched = %+v", got)
	}
	if list := must(ts.List(ctx, owner.ID, used))(t); len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("list = %v", tokenIDs(list))
	}
	if list := must(ts.List(ctx, owner.ID, a.ExpiresAt.Add(time.Second)))(t); len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("list after a expired = %v", tokenIDs(list))
	}

	isErr(t, store.ErrNotFound)(nil, ts.Revoke(ctx, other.ID, a.ID, used))
	ok(t, ts.Revoke(ctx, owner.ID, a.ID, used))
	isErr(t, store.ErrNotFound)(nil, ts.Revoke(ctx, owner.ID, a.ID, used))
	isErr(t, store.ErrNotFound)(nil, ts.Touch(ctx, a.ID, used))
	if got, _, _, _ := ts.Lookup(ctx, a.ID); got.RevokedAt == nil || got.Live(used) {
		t.Fatalf("revoked token = %+v", got)
	}
	if n := must(ts.RevokeUser(ctx, owner.ID, used))(t); n != 1 {
		t.Fatalf("revoked %d tokens, want 1 (b)", n)
	}
	if list := must(ts.List(ctx, owner.ID, used))(t); len(list) != 0 {
		t.Fatalf("list after revoking all = %v", tokenIDs(list))
	}

	// Disabling the owner revokes its tokens; a role change does not.
	e2 := newToken("3123456789abcdef", other.ID, "secret-e2", t0, nil)
	must(us.Update(ctx, other.ID, store.UserPatch{Role: strp(store.RoleOperator)}))(t)
	if got, _, _, _ := ts.Lookup(ctx, e2.ID); got.RevokedAt != nil {
		t.Fatalf("role change revoked the token: %+v", got)
	}
	must(us.Update(ctx, other.ID, store.UserPatch{Disabled: boolp(true)}))(t)
	if list := must(ts.List(ctx, other.ID, used))(t); len(list) != 0 {
		t.Fatalf("after disabling = %v, want none", tokenIDs(list))
	}
	if _, _, u, _ := ts.Lookup(ctx, e2.ID); !u.Disabled {
		t.Fatalf("lookup does not show the owner disabled: %+v", u)
	}
	// Deleting the owner takes its tokens with it.
	ok(t, us.Delete(ctx, other.ID))
	_, _, _, err = ts.Lookup(ctx, e2.ID)
	isErr(t, store.ErrNotFound)(nil, err)
}

func tokenIDs(ts []store.APIToken) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}
	return out
}

package storetest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func sameAccess(a, b store.UserAccess) bool {
	return a.AllAgents == b.AllAgents && slices.Equal(a.AgentIDs, b.AgentIDs) && slices.Equal(a.Grants, b.Grants)
}

// testAccess covers agent access and grants: a new user has none, a set
// replaces them, values outside the contract are refused, and deleting the
// user or an agent removes its rows.
func testAccess(t *testing.T, s store.Store) {
	ctx := context.Background()
	acc := s.Access()
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	admin := must(s.Users().Create(ctx, store.NewUser{Username: "admin", Role: store.RoleAdmin, PasswordHash: "h"}))(t)
	viewer := must(s.Users().Create(ctx, store.NewUser{Username: "viewer", Role: store.RoleViewer, PasswordHash: "h"}))(t)

	none := store.UserAccess{AgentIDs: []string{}, Grants: []string{}}
	if got := must(acc.Get(ctx, viewer.ID))(t); !sameAccess(got, none) {
		t.Fatalf("new user access = %+v, want none", got)
	}
	isErr(t, store.ErrNotFound)(acc.Get(ctx, "usr_missing"))
	isErr(t, store.ErrNotFound)(nil, acc.Set(ctx, "usr_missing", store.UserAccess{Grants: []string{"logs:export"}}, admin.ID, at))

	ok(t, acc.Set(ctx, viewer.ID, store.UserAccess{
		AgentIDs: []string{"a2", "a1", "a2"}, Grants: []string{"logs:export", "logs:read-sensitive", "logs:export"},
	}, admin.ID, at))
	want := store.UserAccess{AgentIDs: []string{"a1", "a2"}, Grants: []string{"logs:export", "logs:read-sensitive"}}
	if got := must(acc.Get(ctx, viewer.ID))(t); !sameAccess(got, want) {
		t.Fatalf("access = %+v, want %+v", got, want)
	}

	// A set replaces: a1 and logs:read-sensitive go, a3 comes.
	ok(t, acc.Set(ctx, viewer.ID, store.UserAccess{AgentIDs: []string{"a2", "a3"}, Grants: []string{"logs:export"}}, admin.ID, at))
	want = store.UserAccess{AgentIDs: []string{"a2", "a3"}, Grants: []string{"logs:export"}}
	if got := must(acc.Get(ctx, viewer.ID))(t); !sameAccess(got, want) {
		t.Fatalf("replaced access = %+v, want %+v", got, want)
	}

	// Every agent drops the list; nothing clears everything.
	ok(t, acc.Set(ctx, viewer.ID, store.UserAccess{AllAgents: true, AgentIDs: []string{"a9"}}, "", at))
	want = store.UserAccess{AllAgents: true, AgentIDs: []string{}, Grants: []string{}}
	if got := must(acc.Get(ctx, viewer.ID))(t); !sameAccess(got, want) {
		t.Fatalf("all-agents access = %+v, want %+v", got, want)
	}
	ok(t, acc.Set(ctx, viewer.ID, store.UserAccess{}, admin.ID, at))
	if got := must(acc.Get(ctx, viewer.ID))(t); !sameAccess(got, none) {
		t.Fatalf("cleared access = %+v, want none", got)
	}

	for _, bad := range []store.UserAccess{
		{AgentIDs: []string{"*"}},
		{AgentIDs: []string{""}},
		{AgentIDs: []string{"-a"}},
		{Grants: []string{"logs"}},
		{Grants: []string{"Logs:read"}},
		{Grants: []string{"logs:read:x"}},
	} {
		isErr(t, store.ErrInvalid)(nil, acc.Set(ctx, viewer.ID, bad, admin.ID, at))
	}
	if got := must(acc.Get(ctx, viewer.ID))(t); !sameAccess(got, none) {
		t.Fatalf("refused sets changed access to %+v", got)
	}

	// Deleting an agent removes it from every user's list.
	ag := must(s.Agents().Create(ctx, store.NewAgent{Name: "edge", URL: "http://edge:5000"}))(t)
	ok(t, acc.Set(ctx, viewer.ID, store.UserAccess{AgentIDs: []string{ag.ID, "a1"}}, admin.ID, at))
	ok(t, s.Agents().Delete(ctx, ag.ID))
	if got := must(acc.Get(ctx, viewer.ID))(t); !slices.Equal(got.AgentIDs, []string{"a1"}) {
		t.Fatalf("after deleting the agent, agents = %v", got.AgentIDs)
	}

	// Deleting the user deletes its access; a user recreated with the same
	// name starts with none.
	ok(t, acc.Set(ctx, viewer.ID, store.UserAccess{AllAgents: true, Grants: []string{"logs:export"}}, admin.ID, at))
	ok(t, s.Users().Delete(ctx, viewer.ID))
	isErr(t, store.ErrNotFound)(acc.Get(ctx, viewer.ID))
	again := must(s.Users().Create(ctx, store.NewUser{Username: "viewer", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	if got := must(acc.Get(ctx, again.ID))(t); !sameAccess(got, none) {
		t.Fatalf("recreated user access = %+v, want none", got)
	}
}

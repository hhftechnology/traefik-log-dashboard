package storetest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// testEnvAgentSync covers Agents.SyncEnv: environment agents are added,
// left alone when unchanged, updated in place and removed with their
// selections and grants, while user agents are never touched and an
// environment entry can't take over a user agent's ID.
func testEnvAgentSync(t *testing.T, s store.Store) {
	ctx := context.Background()
	ag := s.Agents()
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	empty := must(ag.SyncEnv(ctx, nil))(t)
	if len(empty.Added)+len(empty.Updated)+len(empty.Removed) != 0 || len(must(ag.List(ctx))(t)) != 0 {
		t.Fatalf("sync of nothing = %+v, agents %v", empty, must(ag.List(ctx))(t))
	}

	user := must(ag.Create(ctx, store.NewAgent{Name: "mine", URL: "http://mine:5000", Token: "user-secret"}))(t)
	one := store.EnvAgent{ID: "agent-env-1", Name: "Agent 1", URL: "http://one:5000", Token: "t1", Tags: []string{"a"}}
	two := store.EnvAgent{ID: "agent-env-2", Name: "Agent 2", URL: "http://two:5000", Token: "t2", Location: "off-site"}
	res := must(ag.SyncEnv(ctx, []store.EnvAgent{one, two}))(t)
	if !slices.Equal(res.Added, []string{"agent-env-1", "agent-env-2"}) || len(res.Updated)+len(res.Removed) != 0 {
		t.Fatalf("first sync = %+v", res)
	}
	got := must(ag.Get(ctx, "agent-env-1"))(t)
	if got.Source != store.SourceEnv || got.Location != "on-site" || got.ConfiguredURL != one.URL ||
		got.Status != "checking" || !got.HasToken || !slices.Equal(got.Tags, one.Tags) {
		t.Fatalf("env agent = %+v", got)
	}
	if tok := must(ag.Credential(ctx, "agent-env-2"))(t); tok != "t2" {
		t.Fatalf("credential = %q", tok)
	}

	// Run-time fields survive a sync that changes nothing else.
	status := "online"
	ok(t, func() error {
		_, err := ag.Update(ctx, "agent-env-1", store.AgentPatch{Status: &status, LastSeen: &at})
		return err
	}())
	res = must(ag.SyncEnv(ctx, []store.EnvAgent{one, two}))(t)
	if len(res.Added)+len(res.Updated)+len(res.Removed) != 0 {
		t.Fatalf("unchanged sync = %+v, want no change", res)
	}
	before := must(ag.Get(ctx, "agent-env-1"))(t)

	// A rename under the same ID updates the row in place.
	one.Name, one.Token = "Edge", "t1-new"
	res = must(ag.SyncEnv(ctx, []store.EnvAgent{one, two}))(t)
	if !slices.Equal(res.Updated, []string{"agent-env-1"}) || len(res.Added)+len(res.Removed) != 0 {
		t.Fatalf("rename sync = %+v", res)
	}
	after := must(ag.Get(ctx, "agent-env-1"))(t)
	if after.Name != "Edge" || after.Number != before.Number || after.Status != "online" || after.LastSeen == nil {
		t.Fatalf("renamed agent = %+v, before %+v", after, before)
	}
	if tok := must(ag.Credential(ctx, "agent-env-1"))(t); tok != "t1-new" {
		t.Fatalf("credential after rename = %q", tok)
	}

	// Removing agent-env-2 clears its selections and grants, and nothing
	// else: the user agent and its selection stay.
	viewer := must(s.Users().Create(ctx, store.NewUser{Username: "viewer", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	other := must(s.Users().Create(ctx, store.NewUser{Username: "other", Role: store.RoleViewer, PasswordHash: "h"}))(t)
	must(s.Selection().Set(ctx, viewer.ID, []string{"agent-env-2"}))(t)
	must(s.Selection().Set(ctx, other.ID, []string{user.ID}))(t)
	ok(t, s.Access().Set(ctx, viewer.ID, store.UserAccess{AgentIDs: []string{"agent-env-2", user.ID}}, "", at))
	res = must(ag.SyncEnv(ctx, []store.EnvAgent{one}))(t)
	if !slices.Equal(res.Removed, []string{"agent-env-2"}) || res.ClearedSelections != 1 {
		t.Fatalf("removal sync = %+v", res)
	}
	isErr(t, store.ErrNotFound)(ag.Get(ctx, "agent-env-2"))
	if sel := must(s.Selection().Get(ctx, viewer.ID))(t); len(sel.AgentIDs) != 0 {
		t.Fatalf("selection of the removed agent = %+v, want no agent", sel)
	}
	if sel := must(s.Selection().Get(ctx, other.ID))(t); !slices.Equal(sel.AgentIDs, []string{user.ID}) {
		t.Fatalf("user agent selection = %+v", sel)
	}
	if acc := must(s.Access().Get(ctx, viewer.ID))(t); !slices.Equal(acc.AgentIDs, []string{user.ID}) {
		t.Fatalf("access after removal = %+v", acc)
	}
	if got := must(ag.Get(ctx, user.ID))(t); got.Name != "mine" || must(ag.Credential(ctx, user.ID))(t) != "user-secret" {
		t.Fatalf("user agent changed: %+v", got)
	}

	// An entry can't take over a user agent, and a refused sync writes nothing.
	isErr(t, store.ErrConflict)(ag.SyncEnv(ctx, []store.EnvAgent{{ID: user.ID, Name: "x", URL: "http://x"}}))
	if _, err := ag.Get(ctx, "agent-env-1"); err != nil {
		t.Fatalf("refused sync removed agent-env-1: %v", err)
	}
	isErr(t, store.ErrInvalid)(ag.SyncEnv(ctx, []store.EnvAgent{one, one}))
	isErr(t, store.ErrInvalid)(ag.SyncEnv(ctx, []store.EnvAgent{{ID: "bad id", Name: "x", URL: "http://x"}}))
	isErr(t, store.ErrInvalid)(ag.SyncEnv(ctx, []store.EnvAgent{{ID: "agent-env-x", Name: "x", URL: ""}}))

	// An empty environment removes every environment agent and only those.
	res = must(ag.SyncEnv(ctx, nil))(t)
	list := must(ag.List(ctx))(t)
	if !slices.Equal(res.Removed, []string{"agent-env-1"}) || len(list) != 1 || list[0].ID != user.ID {
		t.Fatalf("empty sync = %+v, agents %+v", res, list)
	}
}

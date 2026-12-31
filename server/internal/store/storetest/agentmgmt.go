package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// testAgentManagement covers what the v1 agent API (T11.2) adds to an
// agent: enabled, its registration times and a refused duplicate URL.
func testAgentManagement(t *testing.T, s store.Store) {
	ctx := context.Background()
	ag := s.Agents()
	a := must(ag.Create(ctx, store.NewAgent{Name: "a", URL: "http://a:5000", UniqueURL: true}))(t)
	if !a.Enabled || a.CreatedAt.IsZero() || !a.UpdatedAt.Equal(a.CreatedAt) {
		t.Fatalf("new agent = %+v", a)
	}
	off := must(ag.Create(ctx, store.NewAgent{Name: "off", URL: "http://off:5000", Disabled: true}))(t)
	if off.Enabled {
		t.Fatalf("disabled agent = %+v", off)
	}
	// The same URL with another case or a trailing slash is the same agent.
	isErr(t, store.ErrConflict)(ag.Create(ctx, store.NewAgent{Name: "dup", URL: "HTTP://A:5000/", UniqueURL: true}))
	other := "http://off:5000/"
	isErr(t, store.ErrConflict)(ag.Update(ctx, a.ID, store.AgentPatch{URL: &other, UniqueURL: true}))
	// An agent may keep its own URL.
	same := "http://a:5000"
	must(ag.Update(ctx, a.ID, store.AgentPatch{URL: &same, UniqueURL: true}))(t)
	// Without UniqueURL the store accepts a repeated URL, as before.
	must(ag.Create(ctx, store.NewAgent{Name: "twin", URL: "http://a:5000"}))(t)

	// Health fields don't change UpdatedAt; the registration does.
	cur := must(ag.Get(ctx, a.ID))(t)
	status := "online"
	h := must(ag.Update(ctx, a.ID, store.AgentPatch{Status: &status}))(t)
	if !h.UpdatedAt.Equal(cur.UpdatedAt) {
		t.Fatalf("status changed updatedAt: %v -> %v", cur.UpdatedAt, h.UpdatedAt)
	}
	disabled := false
	d := must(ag.Update(ctx, a.ID, store.AgentPatch{Enabled: &disabled}))(t)
	if d.Enabled || d.UpdatedAt.Before(cur.UpdatedAt) || !d.CreatedAt.Equal(a.CreatedAt) {
		t.Fatalf("disabled = %+v", d)
	}
	if got := must(ag.Get(ctx, a.ID))(t); got.Enabled {
		t.Fatalf("read back enabled = %v", got.Enabled)
	}

	// An environment agent can be neither disabled nor registered disabled.
	e := must(ag.Create(ctx, store.NewAgent{ID: "agent-env-x", Name: "x", URL: "http://x", Source: store.SourceEnv}))(t)
	if !e.Enabled {
		t.Fatalf("env agent = %+v", e)
	}
	isErr(t, store.ErrImmutable)(ag.Update(ctx, e.ID, store.AgentPatch{Enabled: &disabled}))
	isErr(t, store.ErrInvalid)(ag.Create(ctx, store.NewAgent{ID: "agent-env-y", Name: "y", URL: "http://y", Source: store.SourceEnv, Disabled: true}))
}

// testAgentBulk checks that one bulk call applies to every agent it can,
// reports the others, and writes nothing when it fails as a whole.
func testAgentBulk(t *testing.T, s store.Store) {
	ctx := context.Background()
	ag := s.Agents()
	a := must(ag.Create(ctx, store.NewAgent{Name: "a", URL: "http://a"}))(t)
	b := must(ag.Create(ctx, store.NewAgent{Name: "b", URL: "http://b"}))(t)
	e := must(ag.Create(ctx, store.NewAgent{ID: "agent-env-e", Name: "e", URL: "http://e", Source: store.SourceEnv}))(t)
	must(s.Selection().Set(ctx, "u1", []string{a.ID, b.ID}))(t)

	out := must(ag.Bulk(ctx, store.BulkDisable, []string{a.ID, "missing", e.ID, b.ID}))(t)
	wantErrs := []error{nil, store.ErrNotFound, store.ErrImmutable, nil}
	for i, o := range out {
		if o.ID != []string{a.ID, "missing", e.ID, b.ID}[i] || !errMatches(o.Err, wantErrs[i]) {
			t.Fatalf("bulk disable outcome %d = %+v, want %v", i, o, wantErrs[i])
		}
	}
	for _, id := range []string{a.ID, b.ID} {
		if must(ag.Get(ctx, id))(t).Enabled {
			t.Fatalf("%s still enabled", id)
		}
	}
	if !must(ag.Get(ctx, e.ID))(t).Enabled {
		t.Fatal("environment agent was disabled")
	}
	must(ag.Bulk(ctx, store.BulkEnable, []string{a.ID}))(t)
	if !must(ag.Get(ctx, a.ID))(t).Enabled {
		t.Fatal("enable did not apply")
	}
	out = must(ag.Bulk(ctx, store.BulkDelete, []string{b.ID, e.ID}))(t)
	if out[0].Err != nil || !errors.Is(out[1].Err, store.ErrImmutable) {
		t.Fatalf("bulk delete = %+v", out)
	}
	isErr(t, store.ErrNotFound)(ag.Get(ctx, b.ID))
	if sel := must(s.Selection().Get(ctx, "u1"))(t); len(sel.AgentIDs) != 1 || sel.AgentIDs[0] != a.ID {
		t.Fatalf("selection after bulk delete = %+v", sel)
	}
	isErr(t, store.ErrInvalid)(ag.Bulk(ctx, "rename", []string{a.ID}))
	isErr(t, store.ErrInvalid)(ag.Bulk(ctx, store.BulkDelete, nil))
	isErr(t, store.ErrInvalid)(ag.Bulk(ctx, store.BulkDelete, []string{a.ID, a.ID}))
	if _, err := ag.Get(ctx, a.ID); err != nil {
		t.Fatalf("refused bulk call changed %s: %v", a.ID, err)
	}
}

// testAgentImport checks conflicts by URL, replace, dry runs and the
// refusal of environment agents and entries that name an ID.
func testAgentImport(t *testing.T, s store.Store) {
	ctx := context.Background()
	ag := s.Agents()
	reg := must(ag.Create(ctx, store.NewAgent{Name: "reg", URL: "http://reg:5000", Token: "kept-token"}))(t)
	env := must(ag.Create(ctx, store.NewAgent{ID: "agent-env-x", Name: "x", URL: "http://env:5000", Source: store.SourceEnv}))(t)
	entries := []store.NewAgent{
		{Name: "new", URL: "http://new:5000", Token: "new-token"},
		{Name: "reg2", URL: "http://REG:5000/", Description: "replaced", Disabled: true},
		{Name: "env", URL: "http://env:5000"},
		{Name: "", URL: "http://bad"},
		{Name: "again", URL: "http://new:5000"},
		{ID: "chosen", Name: "id", URL: "http://id"},
	}

	// A dry run reports what an import would do and writes nothing.
	before := must(ag.List(ctx))(t)
	dry := must(ag.Import(ctx, entries, store.ImportOptions{Replace: true, DryRun: true}))(t)
	if len(must(ag.List(ctx))(t)) != len(before) {
		t.Fatal("dry run wrote agents")
	}
	if got := must(ag.Get(ctx, reg.ID))(t); got.Name != "reg" || !got.Enabled {
		t.Fatalf("dry run replaced: %+v", got)
	}
	checkImport(t, dry, true)

	// Skip: the registered URL is a conflict naming the agent.
	skip := must(ag.Import(ctx, entries, store.ImportOptions{}))(t)
	if skip[0].Err != nil || skip[0].ID == "" || !errors.Is(skip[1].Err, store.ErrConflict) || skip[1].ID != reg.ID {
		t.Fatalf("skip outcomes = %+v", skip)
	}
	if tok := must(ag.Credential(ctx, skip[0].ID))(t); tok != "new-token" {
		t.Fatal("imported token not stored")
	}
	if !errors.Is(skip[4].Err, store.ErrConflict) || skip[4].ID != skip[0].ID {
		t.Fatalf("an entry repeating an earlier one = %+v", skip[4])
	}
	if got := must(ag.Get(ctx, reg.ID))(t); got.Name != "reg" {
		t.Fatalf("skip changed the registered agent: %+v", got)
	}

	// Replace: the registered agent takes the entry; without a token in the
	// entry its token is kept. The environment agent is never replaced.
	rep := must(ag.Import(ctx, []store.NewAgent{entries[1], entries[2]}, store.ImportOptions{Replace: true}))(t)
	if rep[0].Err != nil || !rep[0].Replaced || rep[0].ID != reg.ID {
		t.Fatalf("replace outcome = %+v", rep[0])
	}
	got := must(ag.Get(ctx, reg.ID))(t)
	if got.Name != "reg2" || got.Description != "replaced" || got.Enabled || got.URL != "http://reg:5000" {
		t.Fatalf("replaced agent = %+v", got)
	}
	if tok := must(ag.Credential(ctx, reg.ID))(t); tok != "kept-token" {
		t.Fatal("replace without a token dropped the stored one")
	}
	if !errors.Is(rep[1].Err, store.ErrImmutable) || rep[1].ID != env.ID {
		t.Fatalf("env outcome = %+v", rep[1])
	}
	if e := must(ag.Get(ctx, env.ID))(t); e.Name != "x" || e.Source != store.SourceEnv {
		t.Fatalf("environment agent changed: %+v", e)
	}
}

func checkImport(t *testing.T, out []store.ImportOutcome, replace bool) {
	t.Helper()
	if len(out) != 6 {
		t.Fatalf("outcomes = %+v", out)
	}
	if out[0].Err != nil || out[0].ID == "" {
		t.Fatalf("new entry = %+v", out[0])
	}
	if replace && (out[1].Err != nil || !out[1].Replaced) {
		t.Fatalf("conflicting entry = %+v", out[1])
	}
	if !errors.Is(out[2].Err, store.ErrImmutable) || !errors.Is(out[3].Err, store.ErrInvalid) ||
		!errors.Is(out[4].Err, store.ErrConflict) || !errors.Is(out[5].Err, store.ErrInvalid) {
		t.Fatalf("outcomes = %+v", out)
	}
	for i, o := range out {
		if o.Index != i {
			t.Fatalf("outcome %d has index %d", i, o.Index)
		}
	}
}

func errMatches(got, want error) bool {
	if want == nil {
		return got == nil
	}
	return errors.Is(got, want)
}

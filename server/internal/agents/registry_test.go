package agents

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

const installID = "0123456789abcdef0123456789abcdef"

// location is one store location; open reopens it, as a restart does.
type location struct {
	engine, dir, schema string
}

func (l location) open(t *testing.T) store.Store {
	t.Helper()
	ctx := context.Background()
	var s store.Store
	var err error
	if l.engine == "sqlite" {
		s, err = sqlite.Open(ctx, sqlite.Options{Dir: l.dir, InstallID: installID})
	} else {
		s, err = postgres.Open(ctx, postgres.Options{URL: pgtest.DSN(t), Schema: l.schema, Dir: l.dir,
			InstallID: installID, MaxConns: 4, StartupTimeout: 30 * time.Second})
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// each runs fn on SQLite and on PostgreSQL, each on a new location.
func each(t *testing.T, fn func(t *testing.T, loc location)) {
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, location{engine: "sqlite", dir: t.TempDir()})
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		fn(t, location{engine: "postgres", dir: t.TempDir(), schema: pgtest.Schema(t)})
	})
}

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

// syncEnv parses env as the start does and syncs it into s.
func syncEnv(t *testing.T, s store.Store, env ...string) store.EnvSyncResult {
	t.Helper()
	e, err := ParseEnv(env, config.AgentSettings{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Sync(context.Background(), s.Agents(), e, quiet())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func list(t *testing.T, s store.Store) []store.Agent {
	t.Helper()
	l, err := s.Agents().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func agentIDs(as []store.Agent) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

func newUser(t *testing.T, s store.Store, name string) store.User {
	t.Helper()
	u, err := s.Users().Create(context.Background(), store.NewUser{Username: name, Role: store.RoleViewer, PasswordHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestNoAgentsConfiguredNoPhantom(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		u := newUser(t, s, "viewer")
		res := syncEnv(t, s)
		if got := list(t, s); len(got) != 0 || len(res.Added) != 0 {
			t.Fatalf("agents after empty sync = %+v (result %+v), want none", got, res)
		}
		if _, err := s.Selection().Get(context.Background(), u.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("selection = %v, want none", err)
		}
	})
}

func TestIndexedEnvAgentsSync(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		syncEnv(t, s, "AGENT_1_URL=http://a:5000", "AGENT_1_NAME=Edge", "AGENT_2_URL=http://b:5000", "AGENT_2_LOCATION=off-site")
		got := list(t, s)
		if !slices.Equal(agentIDs(got), []string{"agent-env-1", "agent-env-2"}) || got[0].Name != "Edge" ||
			got[1].Location != "off-site" || got[0].Source != store.SourceEnv {
			t.Fatalf("agents = %+v", got)
		}
	})
}

func TestJSONEnvAgentsSync(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		syncEnv(t, s, `DASHBOARD_AGENTS_JSON=[{"url":"http://a:5000","name":"A"},{"id":"edge","url":"http://b:5000","tags":["x"]}]`)
		got := list(t, s)
		if !slices.Equal(agentIDs(got), []string{"agent-env-json-1", "agent-env-edge"}) || !slices.Equal(got[1].Tags, []string{"x"}) {
			t.Fatalf("agents = %+v", got)
		}
	})
}

func TestEnvPrecedence(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		all := []string{"AGENT_1_URL=http://a:5000", `DASHBOARD_AGENTS_JSON=[{"url":"http://b:5000"}]`, "AGENT_API_URL=http://c:5000"}
		syncEnv(t, s, all...)
		if got := agentIDs(list(t, s)); !slices.Equal(got, []string{"agent-env-1"}) {
			t.Fatalf("indexed set: %v", got)
		}
		syncEnv(t, s, all[1:]...)
		if got := agentIDs(list(t, s)); !slices.Equal(got, []string{"agent-env-json-1"}) {
			t.Fatalf("JSON set: %v", got)
		}
		syncEnv(t, s, all[2:]...)
		if got := agentIDs(list(t, s)); !slices.Equal(got, []string{"agent-env-default"}) {
			t.Fatalf("legacy set: %v", got)
		}
	})
}

func TestEnvAgentRemovedOnRestartUserAgentKept(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		syncEnv(t, s, "AGENT_1_URL=http://a:5000", "AGENT_2_URL=http://b:5000")
		mine, err := s.Agents().Create(context.Background(), store.NewAgent{Name: "mine", URL: "http://mine:5000"})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		s = loc.open(t)
		res := syncEnv(t, s, "AGENT_1_URL=http://a:5000")
		if !slices.Equal(res.Removed, []string{"agent-env-2"}) {
			t.Fatalf("result = %+v", res)
		}
		if got := agentIDs(list(t, s)); !slices.Equal(got, []string{"agent-env-1", mine.ID}) {
			t.Fatalf("agents = %v", got)
		}
		_ = s.Close()
		s = loc.open(t)
		syncEnv(t, s)
		if got := agentIDs(list(t, s)); !slices.Equal(got, []string{mine.ID}) {
			t.Fatalf("after removing all configuration: %v, want only the user agent", got)
		}
	})
}

func TestEnvAgentImmutableExceptStatus(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		ctx := context.Background()
		syncEnv(t, s, "AGENT_1_URL=http://a:5000")
		name, status := "renamed", "online"
		if _, err := s.Agents().Update(ctx, "agent-env-1", store.AgentPatch{Name: &name}); !errors.Is(err, store.ErrImmutable) {
			t.Fatalf("rename = %v, want ErrImmutable", err)
		}
		if err := s.Agents().Delete(ctx, "agent-env-1"); !errors.Is(err, store.ErrImmutable) {
			t.Fatalf("delete = %v, want ErrImmutable", err)
		}
		if a, err := s.Agents().Update(ctx, "agent-env-1", store.AgentPatch{Status: &status}); err != nil || a.Status != "online" {
			t.Fatalf("status update = %+v, %v", a, err)
		}
	})
}

func TestRegistryPersistsAcrossRestart(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		env := []string{"AGENT_1_URL=http://a:5000", "AGENT_1_TOKEN=s3cret-1", "AGENT_2_URL=http://b:5000"}
		syncEnv(t, s, env...)
		mine, err := s.Agents().Create(context.Background(), store.NewAgent{Name: "mine", URL: "http://mine:5000"})
		if err != nil {
			t.Fatal(err)
		}
		before := list(t, s)
		_ = s.Close()
		s = loc.open(t)
		res := syncEnv(t, s, env...)
		after := list(t, s)
		if len(res.Added)+len(res.Updated)+len(res.Removed) != 0 || !reflect.DeepEqual(before, after) {
			t.Fatalf("restart changed the registry: %+v\nbefore %+v\nafter  %+v", res, before, after)
		}
		if after[2].ID != mine.ID {
			t.Fatalf("user agent lost: %v", agentIDs(after))
		}
	})
}

func TestTwoAgentsDistinctCredentials(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		ctx := context.Background()
		syncEnv(t, s, "AGENT_1_URL=http://a:5000", "AGENT_1_TOKEN=s3cret-1", "AGENT_2_URL=http://b:5000", "AGENT_2_TOKEN=s3cret-2")
		for id, want := range map[string]string{"agent-env-1": "s3cret-1", "agent-env-2": "s3cret-2"} {
			if got, err := s.Agents().Credential(ctx, id); err != nil || got != want {
				t.Fatalf("credential of %s = %q, %v", id, got, err)
			}
		}
	})
}

func TestExplicitIDStableAcrossRename(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		syncEnv(t, s, "AGENT_1_URL=http://a:5000", "AGENT_1_ID=edge", "AGENT_1_NAME=Edge")
		first := list(t, s)[0]
		// Renamed, moved to another index and given a new URL: same agent.
		res := syncEnv(t, s, "AGENT_7_URL=http://a2:5000", "AGENT_7_ID=edge", "AGENT_7_NAME=Edge box")
		got := list(t, s)
		if len(got) != 1 || got[0].ID != "agent-env-edge" || got[0].Number != first.Number || got[0].Name != "Edge box" ||
			!slices.Equal(res.Updated, []string{"agent-env-edge"}) {
			t.Fatalf("agents = %+v, result %+v", got, res)
		}
	})
}

func TestSelectionClearedWhenAgentRemoved(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		ctx := context.Background()
		syncEnv(t, s, "AGENT_1_URL=http://a:5000", "AGENT_2_URL=http://b:5000")
		u := newUser(t, s, "viewer")
		if _, err := s.Selection().Set(ctx, u.ID, []string{"agent-env-2"}); err != nil {
			t.Fatal(err)
		}
		res := syncEnv(t, s, "AGENT_1_URL=http://a:5000")
		if res.ClearedSelections != 1 {
			t.Fatalf("result = %+v", res)
		}
		// No fallback to the first agent: the user has no agent selected.
		if sel, err := s.Selection().Get(ctx, u.ID); err != nil || len(sel.AgentIDs) != 0 {
			t.Fatalf("selection = %+v, %v, want no agent", sel, err)
		}
	})
}

func TestNewEnvAgentsGetNoGrants(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		u := newUser(t, s, "viewer")
		syncEnv(t, s, "AGENT_1_URL=http://a:5000")
		acc, err := s.Access().Get(context.Background(), u.ID)
		if err != nil || acc.AllAgents || len(acc.AgentIDs) != 0 {
			t.Fatalf("access = %+v, %v, want none", acc, err)
		}
	})
}

func TestSyncNeverReturnsTokens(t *testing.T) {
	// The result type has no field a token could travel in.
	rt := reflect.TypeFor[store.EnvSyncResult]()
	for i := range rt.NumField() {
		if f := rt.Field(i); strings.Contains(strings.ToLower(f.Name), "token") || f.Type.Kind() == reflect.Struct {
			t.Fatalf("EnvSyncResult.%s could carry a credential", f.Name)
		}
	}
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		e, err := ParseEnv([]string{"AGENT_1_URL=http://a:5000", "AGENT_1_TOKEN=s3cret-1", "AGENT_1_NAME=s3cret-free"},
			config.AgentSettings{ID: "agent-1", URL: "http://s:5000", Token: "s3cret-2"})
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		res, err := Sync(context.Background(), s.Agents(), e, slog.New(slog.NewJSONHandler(&buf, nil)))
		if err != nil {
			t.Fatal(err)
		}
		if out := buf.String() + strings.Join(res.Added, ","); strings.Contains(out, "s3cret-1") || strings.Contains(out, "s3cret-2") {
			t.Fatalf("token in log or result: %s", out)
		}
		for _, a := range list(t, s) {
			if !a.HasToken {
				t.Fatalf("agent %s lost its token", a.ID)
			}
		}
	})
}

func TestSyncRefusesUserAgentID(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		ctx := context.Background()
		mine, err := s.Agents().Create(ctx, store.NewAgent{ID: "agent-env-edge", Name: "mine", URL: "http://mine:5000"})
		if err != nil {
			t.Fatal(err)
		}
		e, err := ParseEnv([]string{"AGENT_1_URL=http://a:5000", "AGENT_1_ID=edge"}, config.AgentSettings{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Sync(ctx, s.Agents(), e, quiet()); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("sync over a user agent = %v, want ErrConflict", err)
		}
		if a, err := s.Agents().Get(ctx, mine.ID); err != nil || a.Source != store.SourceUser || a.URL != "http://mine:5000" {
			t.Fatalf("user agent changed: %+v, %v", a, err)
		}
	})
}

package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest/ingesttest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// collecting starts an app that ingests every agent registered in s with a
// sink that checks each record is counted once.
func collecting(t *testing.T, s store.Store, env map[string]string) *App {
	t.Helper()
	a := newApp(t, loadWith(t, env), WithAuthenticator(acceptAll{}))
	a.StartIngest(s, ingesttest.CountingSink{})
	a.UseAgents(s)
	t.Cleanup(func() { stopApp(a) })
	return a
}

// stopApp ends the background work as a shutdown does.
func stopApp(a *App) {
	a.stopWork()
	a.workers.Wait()
	a.stream.Hubs().Wait()
}

func synthetic(t *testing.T, total int) *ingesttest.Agent {
	t.Helper()
	ag := ingesttest.NewAgent(ingesttest.AgentOptions{Total: total, Overlap: 5})
	t.Cleanup(ag.Close)
	return ag
}

func register(t *testing.T, a *App, name, url string) string {
	t.Helper()
	ag, err := a.agents.get().Create(context.Background(), agents.Input{Name: name, URL: url})
	if err != nil {
		t.Fatal(err)
	}
	return ag.ID
}

func change(t *testing.T, a *App, id string, c agents.Change) {
	t.Helper()
	if _, err := a.agents.get().Update(context.Background(), id, c); err != nil {
		t.Fatal(err)
	}
}

// counted waits until the store holds exactly records 1..want of the agent.
func counted(t *testing.T, s store.Store, id string, want int) {
	t.Helper()
	var err error
	if !ingesttest.WaitFor(context.Background(), 20*time.Second, func() bool {
		_, err = ingesttest.Check(context.Background(), s.Ingest(), id, want)
		return err == nil
	}) {
		t.Fatalf("agent %s, want records 1..%d once each: %v", id, want, err)
	}
}

func stats(a *App, id string) ingest.Stats {
	for _, st := range a.ingest.Stats() {
		if st.AgentID == id {
			return st
		}
	}
	return ingest.Stats{}
}

func streamStatus(t *testing.T, base, id string) int {
	t.Helper()
	resp, err := http.Get(base + "/api/v1/agents/" + id + "/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// AGT-01: an agent of the v3 variables, one registered before the start and
// one added while the server runs are all ingested and streamed, not only
// the agent of DASHBOARD_AGENT_URL.
func TestEveryRegisteredAgentIsCollected(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	main, env, before, later := synthetic(t, 30), synthetic(t, 20), synthetic(t, 40), synthetic(t, 50)
	if _, err := s.Agents().SyncEnv(ctx, []store.EnvAgent{
		{ID: "agent-1", Name: "agent-1", URL: main.URL()},
		{ID: "agent-env-2", Name: "Agent 2", URL: env.URL()},
	}); err != nil {
		t.Fatal(err)
	}
	old, err := s.Agents().Create(ctx, store.NewAgent{Name: "before", URL: before.URL(), Source: store.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	a := collecting(t, s, map[string]string{"DASHBOARD_AGENT_URL": main.URL()})
	base, _, _ := serve(t, a)
	added := register(t, a, "later", later.URL())

	for id, n := range map[string]int{"agent-1": 30, "agent-env-2": 20, old.ID: 40, added: 50} {
		counted(t, s, id, n)
		if code := streamStatus(t, base, id); code != http.StatusOK {
			t.Errorf("stream of %s answers %d", id, code)
		}
	}
	later.Append(7)
	counted(t, s, added, 57)
	if n := later.Opens(); n != 1 {
		t.Errorf("%d connections to the added agent, want one shared", n)
	}
}

// Disabling an agent stops reading it; enabling it again reads what was
// logged meanwhile, once.
func TestDisabledAgentIsNotCollected(t *testing.T) {
	s := openTestStore(t)
	ag := synthetic(t, 30)
	a := collecting(t, s, nil)
	base, _, _ := serve(t, a)
	id := register(t, a, "edge", ag.URL())
	counted(t, s, id, 30)

	change(t, a, id, agents.Change{Enabled: new(false)})
	if got := a.ingest.Running(); len(got) != 0 {
		t.Fatalf("running = %v after disabling", got)
	}
	if code := streamStatus(t, base, id); code != http.StatusBadGateway {
		t.Errorf("stream of a disabled agent answers %d, want 502", code)
	}
	ag.Append(12)
	change(t, a, id, agents.Change{Enabled: new(true)})
	counted(t, s, id, 42)
	if gaps, err := s.Ingest().Gaps(context.Background(), id); err != nil || len(gaps) != 0 {
		t.Errorf("gaps = %+v, %v", gaps, err)
	}
}

// A new address or token of the same agent resumes where the old
// connection stopped; a change of name leaves the connection alone.
func TestChangedAgentResumes(t *testing.T) {
	s := openTestStore(t)
	ag := synthetic(t, 30)
	u, err := url.Parse(ag.URL())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	proxy.FlushInterval = -1
	moved := httptest.NewServer(proxy)
	t.Cleanup(func() { moved.CloseClientConnections(); moved.Close() })

	a := collecting(t, s, nil)
	id := register(t, a, "edge", ag.URL())
	counted(t, s, id, 30)
	change(t, a, id, agents.Change{Name: new("renamed")})
	if n := ag.Opens(); n != 1 {
		t.Fatalf("a rename opened connection %d", n)
	}
	change(t, a, id, agents.Change{URL: new(moved.URL)})
	ag.Append(10)
	counted(t, s, id, 40)
	change(t, a, id, agents.Change{SetToken: true, Token: new("synthetic-agent-token")})
	ag.Append(10)
	counted(t, s, id, 50)
	if n := ag.Opens(); n != 3 {
		t.Errorf("%d connections, want one per target", n)
	}
	if gaps, err := s.Ingest().Gaps(context.Background(), id); err != nil || len(gaps) != 0 {
		t.Errorf("gaps = %+v, %v", gaps, err)
	}
}

// An address that leads to another agent starts afresh there: that agent's
// log has the same path and lower offsets, and none of its records may be
// taken for replayed ones. The gap says the old position was lost.
func TestAgentReplacedByAnother(t *testing.T) {
	s := openTestStore(t)
	first, second := synthetic(t, 500), synthetic(t, 10)
	second.Reset() // its cursors are its own
	a := collecting(t, s, nil)
	id := register(t, a, "edge", first.URL())
	counted(t, s, id, 500)
	change(t, a, id, agents.Change{URL: new(second.URL())})
	gapped := func() bool {
		gaps, err := s.Ingest().Gaps(context.Background(), id)
		return err == nil && len(gaps) == 1 && gaps[0].Reason == store.GapCursorExpired
	}
	if !ingesttest.WaitFor(context.Background(), 20*time.Second, func() bool { return gapped() && second.Opens() == 2 }) {
		t.Fatal("no cursor_expired gap for the other agent")
	}
	second.Append(25)
	if !ingesttest.WaitFor(context.Background(), 20*time.Second, func() bool { return stats(a, id).Records == 25 }) {
		t.Fatalf("stats = %+v, want the new agent's 25 records", stats(a, id))
	}
	st, err := s.Ingest().State(context.Background(), id)
	if err != nil || len(st.Progress) != 1 || st.Progress[0].Offset != 35*100 {
		t.Errorf("state = %+v, %v; want the new agent's position", st, err)
	}
}

// A deleted agent is not read any more, and its streams answer 404.
func TestDeletedAgentStops(t *testing.T) {
	s := openTestStore(t)
	one, two := synthetic(t, 10), synthetic(t, 10)
	a := collecting(t, s, nil)
	base, _, _ := serve(t, a)
	gone, kept := register(t, a, "one", one.URL()), register(t, a, "two", two.URL())
	counted(t, s, gone, 10)
	counted(t, s, kept, 10)
	if err := a.agents.get().Delete(context.Background(), gone); err != nil {
		t.Fatal(err)
	}
	if got := a.ingest.Running(); !slices.Equal(got, []string{kept}) {
		t.Fatalf("running = %v, want only %s", got, kept)
	}
	if code := streamStatus(t, base, gone); code != http.StatusNotFound {
		t.Errorf("stream of a deleted agent answers %d", code)
	}
	two.Append(5)
	counted(t, s, kept, 15)
}

// After a restart every agent goes on from its stored position.
func TestRestartResumesEveryAgent(t *testing.T) {
	s := openTestStore(t)
	one, two := synthetic(t, 30), synthetic(t, 20)
	a := collecting(t, s, nil)
	first, second := register(t, a, "one", one.URL()), register(t, a, "two", two.URL())
	counted(t, s, first, 30)
	counted(t, s, second, 20)
	stopApp(a)
	one.Append(11)
	two.Append(13)
	collecting(t, s, nil)
	counted(t, s, first, 41)
	counted(t, s, second, 33)
	for _, id := range []string{first, second} {
		if gaps, err := s.Ingest().Gaps(context.Background(), id); err != nil || len(gaps) != 0 {
			t.Errorf("gaps of %s = %+v, %v", id, gaps, err)
		}
	}
}

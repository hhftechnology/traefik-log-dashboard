package stream

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

// people signs in several callers by bearer token and keeps what each may
// do, which a test changes while streams are open.
type people struct {
	mu      sync.Mutex
	users   map[string]auth.Principal // token -> caller
	revoked map[string]bool           // tokens that no longer sign in
	access  map[string]policy.Subject // user ID -> access
}

func newPeople() *people {
	return &people{
		users: map[string]auth.Principal{
			userToken:      {ID: "admin-1", Role: policy.Admin},
			"viewer-token": {ID: "viewer-1", Role: policy.Viewer},
			"other-token":  {ID: "viewer-2", Role: policy.Viewer},
		},
		revoked: map[string]bool{},
		access: map[string]policy.Subject{
			"viewer-1": {Role: policy.Viewer, Agents: []string{testAgent}},
			"viewer-2": {Role: policy.Viewer, Agents: []string{"agent-2"}},
		},
	}
}

func (p *people) Authenticate(r *http.Request) (auth.Principal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tok, _ := auth.BearerToken(r)
	pr, ok := p.users[tok]
	if !ok || p.revoked[tok] {
		return auth.Principal{}, auth.ErrUnauthenticated
	}
	return pr, nil
}

func (p *people) Subject(_ context.Context, pr auth.Principal) (policy.Subject, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.access[pr.ID]; ok {
		return s, nil
	}
	return policy.Subject{Role: pr.Role}, nil
}

func (p *people) set(userID string, s policy.Subject) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.access[userID] = s
}

func (p *people) revoke(token string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.revoked[token] = true
}

func withPeople(p *people, changes *policy.Changes, recheck time.Duration) harnessOption {
	return func(o *Options, _ *agentclient.Options) {
		o.Auth, o.Policy, o.Changes, o.RecheckInterval = p, p, changes, recheck
	}
}

func as(token string) map[string]string { return map[string]string{"Authorization": "Bearer " + token} }

// expectRevoked reads the end event of a stream whose caller lost access:
// reason revoked and no retry, then the connection closes.
func (c *client) expectRevoked() {
	c.t.Helper()
	e := c.expect("end")
	if e["reason"] != "revoked" || e["retryAfterMs"] != nil {
		c.t.Fatalf("end = %v, want reason revoked and no retry", e)
	}
	c.expectEOF()
}

func streamStatus(t *testing.T, h *harness, agentID, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, h.srv.URL+"/api/v1/agents/"+agentID+"/logs/stream", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		return resp.StatusCode, ""
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestStreamEndsOnGrantRemoved: a viewer's stream ends with revoked as soon
// as an administrator takes the agent away and tells the streams.
func TestStreamEndsOnGrantRemoved(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	p, changes := newPeople(), policy.NewChanges()
	h := newHarness(t, agent.srv.URL, withPeople(p, changes, time.Hour))
	c := h.open(as("viewer-token"))
	c.expect("checkpoint")
	agent.next(t) <- agentBatch(1, 1)
	c.expectLog(1, 1)
	c.expect("checkpoint")

	// Another user's change wakes nothing that matters to this stream.
	changes.Changed("viewer-2")
	p.set("viewer-1", policy.Subject{Role: policy.Viewer, Agents: []string{"agent-2"}})
	changes.Changed("viewer-1")
	c.expectRevoked()
	if code, _ := streamStatus(t, h, testAgent, "viewer-token"); code != http.StatusForbidden {
		t.Fatalf("reconnect after the grant was removed = %d, want 403", code)
	}
}

// TestStreamRechecksPeriodically: without being told, an open stream still
// notices lost access within its re-check interval.
func TestStreamRechecksPeriodically(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	p := newPeople()
	h := newHarness(t, agent.srv.URL, withPeople(p, nil, 50*time.Millisecond))
	c := h.open(as("viewer-token"))
	c.expect("checkpoint")
	agent.next(t)
	p.set("viewer-1", policy.Subject{Role: policy.Viewer})
	c.expectRevoked()
}

// TestStreamEndsWhenSessionEnds: a role change, a disabled account or a
// sign-out ends the caller's sessions, and with them its open streams.
func TestStreamEndsWhenSessionEnds(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	p, changes := newPeople(), policy.NewChanges()
	h := newHarness(t, agent.srv.URL, withPeople(p, changes, time.Hour))
	viewer := h.open(as("viewer-token"))
	viewer.expect("checkpoint")
	up := agent.next(t)
	admin := h.open(nil)
	admin.expect("checkpoint")
	p.revoke("viewer-token")
	changes.Changed("viewer-1")
	viewer.expectRevoked()
	// The administrator's stream of the same agent goes on.
	up <- agentBatch(1, 1)
	admin.expectLog(1, 1)
}

// TestStreamDeniedAgentForbidden: an agent the caller may not see answers
// 403, whether it exists or not, so the answer says nothing about which
// agents exist; a caller with no permission at all is refused too.
func TestStreamDeniedAgentForbidden(t *testing.T) {
	agent := newFakeAgent(t)
	p := newPeople()
	p.users["nobody-token"] = auth.Principal{ID: "nobody", Role: "guest"}
	h := newHarness(t, agent.srv.URL, withPeople(p, nil, time.Hour))
	for _, tc := range []struct{ token, agentID string }{
		{"other-token", testAgent},
		{"other-token", "no-such-agent"},
		{"viewer-token", "agent-2"},
		{"nobody-token", testAgent},
	} {
		if code, body := streamStatus(t, h, tc.agentID, tc.token); code != http.StatusForbidden {
			t.Errorf("%s reading %s = %d %s, want 403", tc.token, tc.agentID, code, body)
		}
	}
	if code, _ := streamStatus(t, h, "agent-2", "other-token"); code != http.StatusNotFound {
		t.Errorf("an allowed agent that is not configured = %d, want 404", code)
	}
	if agent.requestCount() != 0 {
		t.Errorf("refused streams reached the agent %d times", agent.requestCount())
	}
}

// TestCachedViewNotSharedAcrossPrincipals: the hub keeps recent events of
// an agent for every reader, but a caller without access to the agent is
// refused before it subscribes, however much the hub holds.
func TestCachedViewNotSharedAcrossPrincipals(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	p := newPeople()
	h := newHarness(t, agent.srv.URL, withPeople(p, nil, time.Hour))
	admin := h.open(nil)
	admin.expect("checkpoint")
	agent.next(t) <- agentBatch(1, 3)
	for n := 1; n <= 3; n++ {
		admin.expectLog(n, int64(n))
	}
	admin.expect("checkpoint")
	if code, body := streamStatus(t, h, testAgent, "other-token"); code != http.StatusForbidden {
		t.Fatalf("another user's cached view = %d %s, want 403", code, body)
	}
	// An allowed viewer of the same hub starts at the live edge.
	viewer := h.open(as("viewer-token"))
	if m := viewer.expect("checkpoint"); m["seq"] != float64(0) {
		t.Fatalf("viewer's first checkpoint = %v", m)
	}
}

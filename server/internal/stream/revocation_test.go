package stream

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	sess "github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/token"
)

// accounts is the real account service over a SQLite store, with one
// operator who may see every agent to stream as. changes is what the API
// tells when it revokes something.
type accounts struct {
	svc     *identity.Service
	st      store.Store
	user    store.User
	changes *policy.Changes
}

func newAccounts(t *testing.T) *accounts {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	sd, err := statedir.Open(ctx, statedir.Options{Dir: filepath.Join(dataDir, "v4", "dashboard"), LegacyRoot: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: sd.Dir, InstallID: sd.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	svc, err := identity.NewService(identity.ServiceOptions{Store: s})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.Users().Create(ctx, store.NewUser{Username: "synthetic-operator", Role: store.RoleOperator, PasswordHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Access().Set(ctx, u.ID, store.UserAccess{AllAgents: true}, u.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	return &accounts{svc: svc, st: s, user: u, changes: policy.NewChanges()}
}

func (a *accounts) token(t *testing.T, scopes []string, agents []string) (string, store.APIToken) {
	t.Helper()
	text, tok, err := a.svc.Tokens.Create(context.Background(), a.user, token.Request{Name: "synthetic", Scopes: scopes, AgentIDs: agents})
	if err != nil {
		t.Fatal(err)
	}
	return text, tok
}

// withAccounts makes the harness authenticate with the account service and
// its stored access, and, when told is set, wake streams on changes as the
// API does.
func withAccounts(a *accounts, told bool) harnessOption {
	return func(o *Options, _ *agentclient.Options) {
		o.Auth = a.svc
		o.Policy = policy.StoreSource{Access: a.svc.Access}
		if told {
			o.Changes = a.changes
		}
	}
}

// expectRevoked reads until the end event and checks it says revoked and
// came within limit of start.
func expectRevoked(t *testing.T, c *client, start time.Time, limit time.Duration) time.Duration {
	t.Helper()
	e := c.expect("end")
	took := time.Since(start)
	if e["reason"] != "revoked" {
		t.Fatalf("end = %v, want reason revoked", e)
	}
	if took > limit {
		t.Fatalf("the stream ended %v after the revocation, want at most %v", took, limit)
	}
	c.expectEOF()
	return took
}

func TestRevokedTokenEndsActiveStream(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	a := newAccounts(t)
	h := newHarness(t, agent.srv.URL, withAccounts(a, true))
	text, tok := a.token(t, []string{"logs:read"}, nil)
	c := h.open(map[string]string{token.Header: text})
	c.expect("checkpoint")
	agent.next(t)
	start := time.Now()
	if err := a.svc.Tokens.Revoke(context.Background(), a.user.ID, tok.ID); err != nil {
		t.Fatal(err)
	}
	a.changes.Changed(a.user.ID)
	expectRevoked(t, c, start, 2*time.Second)
	resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", map[string]string{token.Header: text})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reconnecting with the revoked token = %d, want 401", resp.StatusCode)
	}
}

func TestDeviceSessionRevokeImmediate(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	a := newAccounts(t)
	h := newHarness(t, agent.srv.URL, withAccounts(a, true))
	secret, s, err := a.svc.Sessions.Issue(context.Background(), a.user.ID, sess.Meta{IPPrefix: "192.0.2.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	c := h.open(map[string]string{"Cookie": sess.CookieName + "=" + secret})
	c.expect("checkpoint")
	agent.next(t)
	start := time.Now()
	if err := a.svc.Sessions.Revoke(context.Background(), a.user.ID, s.ID); err != nil {
		t.Fatal(err)
	}
	a.changes.Changed(a.user.ID)
	expectRevoked(t, c, start, 2*time.Second)
}

// TestDisabledUserEndsStreams: disabling the user ends its token and
// session streams alike.
func TestDisabledUserEndsStreams(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	a := newAccounts(t)
	h := newHarness(t, agent.srv.URL, withAccounts(a, true))
	text, _ := a.token(t, []string{"logs:read"}, nil)
	secret, _, err := a.svc.Sessions.Issue(context.Background(), a.user.ID, sess.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	byToken := h.open(map[string]string{token.Header: text})
	byToken.expect("checkpoint")
	agent.next(t)
	bySession := h.open(map[string]string{"Cookie": sess.CookieName + "=" + secret})
	bySession.expect("checkpoint")
	start := time.Now()
	yes := true
	if _, err := a.svc.Accounts.Update(context.Background(), a.user.ID, identity.AccountPatch{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	a.changes.Changed(a.user.ID)
	expectRevoked(t, byToken, start, 2*time.Second)
	expectRevoked(t, bySession, start, 2*time.Second)
}

// TestStreamRecheckEndsWithoutBus: a revocation nobody is told about,
// such as one written by the admin command, ends the stream at the next
// re-check.
func TestStreamRecheckEndsWithoutBus(t *testing.T) {
	checkNoGoroutineLeak(t)
	agent := newFakeAgent(t)
	a := newAccounts(t)
	h := newHarness(t, agent.srv.URL, withAccounts(a, false), func(o *Options, _ *agentclient.Options) {
		o.RecheckInterval = 100 * time.Millisecond
	})
	text, tok := a.token(t, []string{"logs:read"}, nil)
	c := h.open(map[string]string{token.Header: text})
	c.expect("checkpoint")
	agent.next(t)
	start := time.Now()
	if err := a.st.APITokens().Revoke(context.Background(), a.user.ID, tok.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	expectRevoked(t, c, start, 2*time.Second)
}

// TestStreamTokenScopeAndAgentLimit: a token without logs:read, or limited
// to other agents, cannot open the stream.
func TestStreamTokenScopeAndAgentLimit(t *testing.T) {
	agent := newFakeAgent(t)
	a := newAccounts(t)
	h := newHarness(t, agent.srv.URL, withAccounts(a, true))
	noLogs, _ := a.token(t, []string{"metrics:read"}, nil)
	otherAgent, _ := a.token(t, []string{"logs:read"}, []string{"agent-2"})
	for name, text := range map[string]string{"scope": noLogs, "agent": otherAgent} {
		resp := h.get(t.Context(), "/api/v1/agents/"+testAgent+"/logs/stream", map[string]string{token.Header: text})
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
}

// TestRevocationLatency measures, over 20 streams, how long a revoked
// token's stream takes to end. The evidence records max and p95.
func TestRevocationLatency(t *testing.T) {
	agent := newFakeAgent(t)
	a := newAccounts(t)
	h := newHarness(t, agent.srv.URL, withAccounts(a, true))
	var took []time.Duration
	for range 20 {
		text, tok := a.token(t, []string{"logs:read"}, nil)
		c := h.open(map[string]string{token.Header: text})
		c.expect("checkpoint")
		start := time.Now()
		if err := a.svc.Tokens.Revoke(context.Background(), a.user.ID, tok.ID); err != nil {
			t.Fatal(err)
		}
		a.changes.Changed(a.user.ID)
		took = append(took, expectRevoked(t, c, start, 2*time.Second))
	}
	slices.Sort(took)
	t.Logf("revocation latency over %d runs: max %v, p95 %v, median %v", len(took), took[len(took)-1], took[18], took[9])
}

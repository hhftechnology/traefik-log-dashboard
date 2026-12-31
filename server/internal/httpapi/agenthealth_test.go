package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// healthChecker registers a1, answering, and a2, whose host does not
// resolve, behind a checker with a fake prober.
func healthChecker(t *testing.T, s store.Store) httpapi.AgentHealthSource {
	ctx := context.Background()
	for _, id := range []string{"a1", "a2"} {
		if _, err := s.Agents().Create(ctx, store.NewAgent{ID: id, Name: id, URL: "http://" + id + ".test:5000"}); err != nil {
			t.Fatal(err)
		}
	}
	return agents.NewChecker(agents.CheckerOptions{
		Agents: s.Agents(),
		Prober: fakeProber(func(_ context.Context, tg agents.Target) agents.Result {
			if tg.ID == "a1" {
				return agents.Result{Status: agents.StatusOnline, LatencyOK: true}
			}
			return agents.Result{Status: agents.StatusOffline, Code: agents.CodeUnresolvable,
				Message: `the agent host "a2.test" does not resolve`}
		}),
	})
}

type fakeProber func(ctx context.Context, t agents.Target) agents.Result

func (f fakeProber) Probe(ctx context.Context, t agents.Target) agents.Result { return f(ctx, t) }

func decodeHealth(t *testing.T, body []byte) gen.AgentHealth {
	t.Helper()
	var h gen.AgentHealth
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		t.Fatalf("not an AgentHealth: %v: %s", err, body)
	}
	return h
}

func TestAgentHealthOperations(t *testing.T) {
	x := newSite(t, siteOptions{agentHealth: healthChecker})
	if w := x.do(t, http.MethodGet, "/api/v1/agents/a1/health", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out = %d", w.Code)
	}
	admin := x.signIn(t, adminName, adminPassword)

	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/health", nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("before a check = %d %s", w.Code, w.Body)
	}
	if h := decodeHealth(t, w.Body.Bytes()); h.Status != "unknown" || !h.CheckedAt.IsNull() || !h.Error.IsNull() {
		t.Fatalf("before a check: %s", w.Body)
	}

	w = x.do(t, http.MethodPost, "/api/v1/agents/a2/health/check", nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("check now = %d %s", w.Code, w.Body)
	}
	h := decodeHealth(t, w.Body.Bytes())
	if h.Status != "offline" || h.Error.MustGet() != agents.CodeUnresolvable || !strings.Contains(h.Message.MustGet(), "a2.test") {
		t.Fatalf("unresolvable agent: %s", w.Body)
	}

	w = x.do(t, http.MethodPost, "/api/v1/agents/a2/health/check", nil, admin)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("second check now = %d %v", w.Code, w.Header())
	}
	var e gen.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Error != "rate_limited" {
		t.Fatalf("error %s", w.Body)
	}

	w = x.do(t, http.MethodGet, "/api/v1/agents/a2/health", nil, admin)
	if h := decodeHealth(t, w.Body.Bytes()); w.Code != http.StatusOK || h.Status != "offline" || h.CheckedAt.IsNull() {
		t.Fatalf("last result = %d %s", w.Code, w.Body)
	}

	if w := x.do(t, http.MethodGet, "/api/v1/agents/a9/health", nil, admin); w.Code != http.StatusNotFound {
		t.Fatalf("unknown agent = %d", w.Code)
	}

	// A viewer limited to a1 can't see a2's health.
	u := x.createUser(t, admin, userName, userPassword)
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})
	viewer := x.signIn(t, userName, userPassword)
	if w := x.do(t, http.MethodGet, "/api/v1/agents/a2/health", nil, viewer); w.Code != http.StatusForbidden {
		t.Fatalf("viewer, other agent = %d", w.Code)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/agents/a1/health", nil, viewer); w.Code != http.StatusOK {
		t.Fatalf("viewer, own agent = %d %s", w.Code, w.Body)
	}
}

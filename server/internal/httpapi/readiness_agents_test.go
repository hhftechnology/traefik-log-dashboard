package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
)

// readyBody is the readiness report as a client reads it.
type readyBody struct {
	Status string `json:"status"`
	Checks []struct {
		Name, Status string
		Required     bool
	} `json:"checks"`
	Agents struct {
		Configured  int64  `json:"configured"`
		Reachable   *int64 `json:"reachable"`
		Unreachable *int64 `json:"unreachable"`
	} `json:"agents"`
}

func getProbe(t *testing.T, r *Readiness, path string) (int, readyBody) {
	t.Helper()
	var logs bytes.Buffer
	w := httptest.NewRecorder()
	newTestHandler(t, &logs, r).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var body readyBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: %v: %s", path, err, w.Body)
	}
	return w.Code, body
}

func counts(n agents.Counts) func() agents.Counts { return func() agents.Counts { return n } }

// TestReadinessWithoutAgentID: readiness needs no agent ID and reports the
// agents it knows (#216). v3's check-status needed an ID and answered 400
// without one.
func TestReadinessWithoutAgentID(t *testing.T) {
	r := NewReadiness()
	r.SetAgents(counts(agents.Counts{Configured: 2, Checked: true, Reachable: 1, Unreachable: 1}))
	code, body := getProbe(t, r, "/api/v1/health/ready")
	if code != http.StatusOK || body.Status != "ok" {
		t.Fatalf("ready = %d %+v", code, body)
	}
	a := body.Agents
	if a.Configured != 2 || a.Reachable == nil || *a.Reachable != 1 || a.Unreachable == nil || *a.Unreachable != 1 {
		t.Fatalf("agents block %+v", a)
	}
}

// TestReadinessNoAgents: no configured agent is not a failure, and the
// counts are known zeros.
func TestReadinessNoAgents(t *testing.T) {
	r := NewReadiness()
	r.SetAgents(counts(agents.Counts{Checked: true}))
	code, body := getProbe(t, r, "/api/v1/health/ready")
	if code != http.StatusOK || body.Agents.Configured != 0 || body.Agents.Reachable == nil || *body.Agents.Reachable != 0 {
		t.Fatalf("ready = %d %+v", code, body)
	}
	// Before the first check the counts are null.
	r.SetAgents(counts(agents.Counts{Configured: 3}))
	_, body = getProbe(t, r, "/api/v1/health/ready")
	if body.Agents.Configured != 3 || body.Agents.Reachable != nil || body.Agents.Unreachable != nil {
		t.Fatalf("before the first check: %+v", body.Agents)
	}
}

// TestReadinessStoreFailure: a failing store makes the server not ready,
// and the agents block still tells it apart from unreachable agents.
func TestReadinessStoreFailure(t *testing.T) {
	r := NewReadiness()
	r.Register("store", true, func(context.Context) error { return errors.New("store unavailable") })
	r.SetAgents(counts(agents.Counts{Configured: 1, Checked: true, Reachable: 1}))
	code, body := getProbe(t, r, "/api/v1/health/ready")
	if code != http.StatusServiceUnavailable || body.Status != "not_ready" {
		t.Fatalf("ready = %d %+v", code, body)
	}
	if len(body.Checks) != 1 || body.Checks[0].Name != "store" || body.Checks[0].Status != "failing" {
		t.Fatalf("checks %+v", body.Checks)
	}
	if body.Agents.Reachable == nil || *body.Agents.Reachable != 1 {
		t.Fatalf("agents %+v", body.Agents)
	}
}

// TestLivenessIndependentOfAgents: every agent unreachable leaves both
// liveness and readiness at 200.
func TestLivenessIndependentOfAgents(t *testing.T) {
	r := NewReadiness()
	r.SetAgents(counts(agents.Counts{Configured: 5, Checked: true, Unreachable: 5}))
	for _, path := range []string{"/api/v1/health/live", "/api/v1/health/ready"} {
		if code, body := getProbe(t, r, path); code != http.StatusOK || body.Status != "ok" {
			t.Fatalf("%s = %d %+v", path, code, body)
		}
	}
}

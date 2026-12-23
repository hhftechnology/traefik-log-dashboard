package app

import (
	"context"
	"log/slog"
	"net/http"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// setupDone is a setup service whose first administrator exists.
type setupDone struct{}

func (setupDone) Required(context.Context) (bool, error) { return false, nil }

func (setupDone) Complete(context.Context, identity.Attempt) (store.User, error) {
	return store.User{}, identity.ErrSetupCompleted
}

// TestNoSetupServesNothingProtected: until UseSetup runs, such as when the
// store could not be opened, protected operations answer 503 while the
// probes still answer.
func TestNoSetupServesNothingProtected(t *testing.T) {
	a, err := New(agentConfig(t, silentAgent(t)), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	base, _, _ := serve(t, a)
	for path, want := range map[string]int{
		"/api/v1/agents/agent-1/logs/stream": http.StatusServiceUnavailable,
		"/api/v1/agents":                     http.StatusServiceUnavailable,
		"/api/v1/setup":                      http.StatusServiceUnavailable,
		"/api/v1/health/live":                http.StatusOK,
	} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
	}
}

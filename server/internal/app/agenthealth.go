package app

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// errNoChecker answers agent health requests before the store has opened.
var errNoChecker = errors.New("agent health checker not started: the store is not open")

// healthSlot holds the agent health checker, started once the store has
// opened. Until then the agent health operations answer 503 and readiness
// reports no agents checked.
type healthSlot struct {
	c atomic.Pointer[agents.Checker]
}

func (h *healthSlot) Health(ctx context.Context, id string) (agents.Result, error) {
	if c := h.c.Load(); c != nil {
		return c.Health(ctx, id)
	}
	return agents.Result{}, errNoChecker
}

func (h *healthSlot) CheckNow(ctx context.Context, id string) (agents.Result, error) {
	if c := h.c.Load(); c != nil {
		return c.CheckNow(ctx, id)
	}
	return agents.Result{}, errNoChecker
}

func (h *healthSlot) Summary() agents.Counts {
	if c := h.c.Load(); c != nil {
		return c.Summary()
	}
	return agents.Counts{}
}

// StartAgentHealth checks every registered agent in the background until
// shutdown, and serves the results through the agent health operations
// and the readiness report's agents block. Agents never make the server
// unready. Call it once, after the registry is synced. The returned
// checker's Notify tells it the registry changed.
func (a *App) StartAgentHealth(ag store.Agents) *agents.Checker {
	c := agents.NewChecker(agents.CheckerOptions{Agents: ag, Logger: a.log})
	a.health.c.Store(c)
	a.Go(c.Run)
	return c
}

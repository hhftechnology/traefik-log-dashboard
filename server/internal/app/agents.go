package app

import (
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// agentsSlot holds the agent service, built once the store has opened.
// Until then the agent operations answer 503.
type agentsSlot struct {
	svc atomic.Pointer[agents.Service]
}

func (s *agentsSlot) get() *agents.Service { return s.svc.Load() }

// UseAgents serves agent registrations, import, export and each user's
// agent selection from s. With DASHBOARD_AGENTS_ENV_ONLY every change is
// refused. An agent deleted through the API has its ingest pipeline and
// open streams stopped, and ingestion and the health checker follow every
// change.
func (a *App) UseAgents(s store.Store) {
	a.agents.svc.Store(&agents.Service{
		Agents:    s.Agents(),
		Selection: s.Selection(),
		EnvOnly:   a.cfg.UI().AgentsEnvOnly,
		Removed:   a.RemoveAgent,
		Changed:   a.agentsChanged,
	})
}

// agentsChanged makes ingestion match the registry before the change is
// answered, and tells the health checker, once started, so new, edited and
// removed agents are seen at once.
func (a *App) agentsChanged() {
	a.collector.refresh(a.workCtx)
	if a.health == nil {
		return
	}
	if c := a.health.c.Load(); c != nil {
		c.Notify()
	}
}

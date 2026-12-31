package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// errNoAgentOps answers forwarded agent operations before the store has
// opened.
var errNoAgentOps = errors.New("agent operations not ready: the store is not open")

// agentOpsSlot gives the forwarded operations (T11.5) the client of a
// registered agent, built once the store has opened. Until then they
// answer 503.
type agentOpsSlot struct {
	src atomic.Pointer[agentOpsSource]
}

func (s *agentOpsSlot) AgentClient(ctx context.Context, id string) (*agentclient.Client, error) {
	if src := s.src.Load(); src != nil {
		return src.client(ctx, id)
	}
	return nil, errNoAgentOps
}

// forget drops the agent's cached client.
func (s *agentOpsSlot) forget(id string) {
	if src := s.src.Load(); src != nil {
		src.forget(id)
	}
}

// agentOpsSource reads each request's agent from the registry, so a
// change of URL, token or enabled state counts at once, and keeps one
// client per agent, so connections are reused. The token is compared by
// hash and never kept outside the client.
type agentOpsSource struct {
	agents store.Agents

	mu      sync.Mutex
	clients map[string]cachedClient
}

type cachedClient struct {
	url   string
	token [sha256.Size]byte
	c     *agentclient.Client
}

func (s *agentOpsSource) client(ctx context.Context, id string) (*agentclient.Client, error) {
	a, err := s.agents.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.forget(id)
		return nil, httpapi.ErrAgentNotFound
	case err != nil:
		return nil, err
	case !a.Enabled:
		return nil, httpapi.ErrAgentDisabled
	}
	token := ""
	if a.HasToken {
		if token, err = s.agents.Credential(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, httpapi.ErrAgentNotFound
			}
			return nil, err
		}
	}
	sum := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[id]; ok && c.url == a.URL && c.token == sum {
		return c.c, nil
	}
	c, err := agentclient.New(a.URL, token, agentclient.Options{})
	if err != nil {
		return nil, fmt.Errorf("agent %s: %w", id, err)
	}
	if old, ok := s.clients[id]; ok {
		old.c.CloseIdleConnections()
	}
	s.clients[id] = cachedClient{url: a.URL, token: sum, c: c}
	return c, nil
}

func (s *agentOpsSource) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[id]; ok {
		c.c.CloseIdleConnections()
		delete(s.clients, id)
	}
}

// UseAgentOps serves the operations forwarded to registered agents: system
// report, access and error log pages and log files.
func (a *App) UseAgentOps(ag store.Agents) {
	a.agentOps.src.Store(&agentOpsSource{agents: ag, clients: map[string]cachedClient{}})
}

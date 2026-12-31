package ingest

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// ManagerOptions are shared by every pipeline a Manager starts.
type ManagerOptions struct {
	Store store.Ingest
	Sinks []Sink
	// BatchRecords and BatchInterval: zero takes the defaults.
	BatchRecords  int
	BatchInterval time.Duration
	Logger        *slog.Logger
}

// Manager runs one pipeline per registered agent.
type Manager struct {
	ctx context.Context
	o   ManagerOptions

	mu   sync.Mutex
	runs map[string]*run
	wg   sync.WaitGroup
}

type run struct {
	p      *Pipeline
	cancel context.CancelFunc
	done   chan struct{}
}

// NewManager returns a manager whose pipelines stop when ctx ends.
func NewManager(ctx context.Context, o ManagerOptions) *Manager {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Manager{ctx: ctx, o: o, runs: map[string]*run{}}
}

// Start starts the agent's pipeline, replacing one already running for it.
func (m *Manager) Start(agentID string, src Source) {
	m.Stop(agentID)
	ctx, cancel := context.WithCancel(m.ctx)
	p := New(Options{AgentID: agentID, Source: src, Store: m.o.Store, Sinks: m.o.Sinks,
		BatchRecords: m.o.BatchRecords, BatchInterval: m.o.BatchInterval, Logger: m.o.Logger})
	r := &run{p: p, cancel: cancel, done: make(chan struct{})}
	m.mu.Lock()
	m.runs[agentID] = r
	m.mu.Unlock()
	m.wg.Go(func() {
		defer close(r.done)
		err := p.Run(ctx)
		m.mu.Lock()
		if m.runs[agentID] == r {
			delete(m.runs, agentID)
		}
		m.mu.Unlock()
		if err != nil && !errors.Is(err, stream.ErrAgentRemoved) {
			m.o.Logger.Error("ingest stopped", "agent_id", agentID, "err", err)
		}
	})
}

// Stop stops the agent's pipeline, when one runs, and waits for it.
func (m *Manager) Stop(agentID string) {
	m.mu.Lock()
	r := m.runs[agentID]
	delete(m.runs, agentID)
	m.mu.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
	}
}

// Running lists the agents whose pipeline runs, in order.
func (m *Manager) Running() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Sorted(maps.Keys(m.runs))
}

// Stats returns each running pipeline's counters, by agent.
func (m *Manager) Stats() []Stats {
	m.mu.Lock()
	ids := slices.Sorted(maps.Keys(m.runs))
	out := make([]Stats, 0, len(ids))
	for _, id := range ids {
		out = append(out, m.runs[id].p.Stats())
	}
	m.mu.Unlock()
	return out
}

// Wait waits until every pipeline has stopped.
func (m *Manager) Wait() { m.wg.Wait() }

package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

const (
	// collectEvery is how often the registry is read again besides after
	// each change made here: it picks up what another dashboard on the same
	// PostgreSQL database changed, and retries a read that failed.
	collectEvery = 30 * time.Second
	// collectTimeout bounds one reading of the registry.
	collectTimeout = 10 * time.Second
)

// collector keeps one stream connection and one ingest pipeline for every
// enabled agent of the registry, and gives the stream handler the same
// connections.
type collector struct {
	client agentclient.Options
	log    *slog.Logger
	hubs   *stream.Hubs

	// syncMu is held from reading the registry until its pipelines match,
	// so a removal never crosses an older reading of the registry.
	syncMu sync.Mutex
	agents store.Agents    // nil until start
	ingest *ingest.Manager // nil until start
	closed bool

	mu   sync.RWMutex
	byID map[string]collected
}

// target is what an agent's connection depends on. The token is kept as a
// hash; only the client holds it.
type target struct {
	url      string
	token    [sha256.Size]byte
	disabled bool
}

func newTarget(url, token string, enabled bool) target {
	return target{url: url, token: sha256.Sum256([]byte(token)), disabled: !enabled}
}

type collected struct {
	target target
	// agent is nil when err says why the agent can't be read.
	agent *stream.Agent
	err   error
}

func newCollector(o agentclient.Options, log *slog.Logger) *collector {
	return &collector{client: o, log: log, byID: map[string]collected{}}
}

// open prepares an agent's connection; nothing is dialed until it is read.
func (c *collector) open(id string, t target, token string) collected {
	if t.disabled {
		return collected{target: t, err: stream.ErrAgentDisabled}
	}
	client, err := agentclient.New(t.url, token, c.client)
	if err != nil {
		return collected{target: t, err: fmt.Errorf("agent %s: %w", id, err)}
	}
	return collected{target: t, agent: &stream.Agent{ID: id, Client: client}}
}

// lookup gives the stream handler an agent's connection.
func (c *collector) lookup(id string) (*stream.Agent, error) {
	e, ok := c.get(id)
	if !ok {
		return nil, stream.ErrUnknownAgent
	}
	return e.agent, e.err
}

// start ingests every registered agent with m from now on.
func (c *collector) start(ctx context.Context, ag store.Agents, m *ingest.Manager) {
	c.syncMu.Lock()
	c.agents, c.ingest = ag, m
	c.syncMu.Unlock()
	c.refresh(ctx)
}

// run repeats the reading of the registry until ctx ends, then waits for
// the pipelines.
func (c *collector) run(ctx context.Context) {
	tick := time.NewTicker(collectEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-tick.C:
			c.refresh(ctx)
		}
	}
	// No pipeline starts once closed is set, so Wait sees them all.
	c.syncMu.Lock()
	c.closed = true
	c.syncMu.Unlock()
	c.ingest.Wait()
}

// closeIdle closes the connections no request uses.
func (c *collector) closeIdle() {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, e := range c.byID {
		if e.agent != nil {
			e.agent.Client.CloseIdleConnections()
		}
	}
}

// refresh makes the pipelines match the registry. A registry that can't be
// read leaves them as they are until the next time.
func (c *collector) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, collectTimeout)
	defer cancel()
	if err := c.sync(ctx); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		c.log.Warn("agents to ingest not read; trying again", "err", err, "wait", collectEvery.String())
	}
}

func (c *collector) sync(ctx context.Context) error {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	if c.agents == nil || c.closed {
		return nil
	}
	list, err := c.agents.List(ctx)
	if err != nil {
		return err
	}
	registered := make(map[string]bool, len(list))
	for _, a := range list {
		token := ""
		if a.HasToken {
			if token, err = c.agents.Credential(ctx, a.ID); errors.Is(err, store.ErrNotFound) {
				continue // removed meanwhile
			} else if err != nil {
				return fmt.Errorf("agent %s credential: %w", a.ID, err)
			}
		}
		registered[a.ID] = true
		c.collect(a.ID, newTarget(a.URL, token, a.Enabled), token)
	}
	for _, id := range c.known() {
		if !registered[id] {
			c.drop(id)
		}
	}
	return nil
}

// collect makes one agent's pipeline match its registration. syncMu is
// held.
func (c *collector) collect(id string, t target, token string) {
	e, ok := c.get(id)
	if !ok || e.target != t {
		why := stream.ErrAgentChanged
		if t.disabled {
			why = stream.ErrAgentDisabled
		}
		// The old entry stays in place until the new one is, so a reader
		// that comes back meanwhile is told to try again, not that the
		// agent is gone.
		c.stop(id, e, why)
		e = c.open(id, t, token)
		if e.err != nil && !t.disabled {
			c.log.Error("agent can't be ingested", "agent_id", id, "err", e.err)
		}
	}
	if e.agent == nil {
		c.put(id, e)
		return
	}
	if slices.Contains(c.ingest.Running(), id) {
		return
	}
	// The pipeline is the agent's first reader, so the stream opens at the
	// stored position and not at the end of the log.
	c.hubs.AwaitDurable(e.agent)
	c.put(id, e)
	c.ingest.Start(id, ingest.HubSource{Hubs: c.hubs, Agent: e.agent})
	c.log.Info("ingesting agent", "agent_id", id)
}

// remove stops reading an agent that was deleted.
func (c *collector) remove(id string) {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	c.drop(id)
}

func (c *collector) drop(id string) {
	e, _ := c.get(id)
	c.stop(id, e, stream.ErrAgentRemoved)
	c.mu.Lock()
	delete(c.byID, id)
	c.mu.Unlock()
}

// stop ends the agent's pipeline, whose committed position stays in the
// store, and its open streams, which are told why. syncMu is held.
func (c *collector) stop(id string, e collected, why error) {
	if c.ingest != nil {
		c.ingest.Stop(id)
	}
	if e.agent != nil {
		c.hubs.Retire(e.agent, why)
		e.agent.Client.CloseIdleConnections()
	}
}

func (c *collector) get(id string) (collected, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.byID[id]
	return e, ok
}

func (c *collector) put(id string, e collected) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byID[id] = e
}

func (c *collector) known() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Collect(maps.Keys(c.byID))
}

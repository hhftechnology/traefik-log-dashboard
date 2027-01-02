package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// Defaults of Options. The reasons are in the evidence of T12.1.
const (
	// DefaultBatchRecords and DefaultBatchInterval bound a batch: it
	// commits at this many new records, or this long after its first item.
	DefaultBatchRecords  = 1000
	DefaultBatchInterval = 250 * time.Millisecond
	// DefaultCommitTimeout bounds one batch's transaction.
	DefaultCommitTimeout = 10 * time.Second
	// DefaultMinBackoff and DefaultMaxBackoff space retries while the
	// store or the agent's hub is unavailable.
	DefaultMinBackoff = 250 * time.Millisecond
	DefaultMaxBackoff = 30 * time.Second

	readItems = 256
)

// Feed is a durable subscription: *stream.Subscriber.
type Feed interface {
	Wake() <-chan struct{}
	Done() <-chan struct{}
	Err() error
	ReadItems(buf []stream.Item) []stream.Item
	Close()
}

// Source opens an agent's durable subscription after an agent cursor.
type Source interface {
	Subscribe(ctx context.Context, agentCursor string) (Feed, error)
}

// HubSource subscribes to an agent's shared hub.
type HubSource struct {
	Hubs  *stream.Hubs
	Agent *stream.Agent
}

// Subscribe joins the hub as its durable subscriber.
func (s HubSource) Subscribe(ctx context.Context, agentCursor string) (Feed, error) {
	sub, err := s.Hubs.Subscribe(ctx, s.Agent, stream.SubscribeOptions{Durable: true, AgentCursor: agentCursor})
	if err != nil {
		return nil, err
	}
	return sub, nil
}

// Options configure one agent's pipeline. Zero values take the defaults.
type Options struct {
	AgentID string
	Source  Source
	Store   store.Ingest
	Sinks   []Sink

	BatchRecords           int
	BatchInterval          time.Duration
	CommitTimeout          time.Duration
	MinBackoff, MaxBackoff time.Duration
	// Logger receives progress and failure records, never record content.
	Logger *slog.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	// BeforeCommit runs inside the batch's transaction after the sinks,
	// and AfterCommit after the commit, before the pipeline moves on. Only
	// the crash tests set them.
	BeforeCommit func(b *Batch)
	AfterCommit  func(b *Batch)
}

func (o *Options) defaults() {
	if o.BatchRecords <= 0 {
		o.BatchRecords = DefaultBatchRecords
	}
	if o.BatchInterval <= 0 {
		o.BatchInterval = DefaultBatchInterval
	}
	if o.CommitTimeout <= 0 {
		o.CommitTimeout = DefaultCommitTimeout
	}
	if o.MinBackoff <= 0 {
		o.MinBackoff = DefaultMinBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultMaxBackoff
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
}

// Stats are a pipeline's counters. They hold no record content.
type Stats struct {
	AgentID    string
	Batches    int64
	Records    int64
	Duplicates int64 // replayed records skipped
	Gaps       int64
	Failures   int64 // batches rolled back or not started for a store error
	// LastCommit and MaxCommit time one batch's transaction; TotalCommit
	// adds them all up.
	LastCommit, MaxCommit, TotalCommit time.Duration
	Paused                             bool // waiting for the store or the agent's hub
}

// Pipeline ingests one agent. Run it once.
type Pipeline struct {
	o Options

	mu    sync.Mutex
	stats Stats
}

// New returns a pipeline for o.AgentID.
func New(o Options) *Pipeline {
	o.defaults()
	// A new pipeline counts as paused until its first subscription
	// succeeds, so no coverage is recorded before ingestion connects.
	return &Pipeline{o: o, stats: Stats{AgentID: o.AgentID, Paused: true}}
}

// Stats returns the pipeline's counters.
func (p *Pipeline) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// errCommit marks a batch the store did not take.
type errCommit struct{ err error }

func (e errCommit) Error() string { return "commit: " + e.err.Error() }
func (e errCommit) Unwrap() error { return e.err }

// Run ingests until ctx ends, the server shuts down or the agent is
// removed. It returns nil on shutdown and stream.ErrAgentRemoved when the
// agent was removed. While the store or the agent's hub fails it waits
// with backoff and resumes from the stored progress.
func (p *Pipeline) Run(ctx context.Context) error {
	o := p.o
	bo := agentclient.Backoff{Min: o.MinBackoff, Max: o.MaxBackoff}
	var prog *progress
	for ctx.Err() == nil {
		err := p.attempt(ctx, &prog)
		switch {
		case ctx.Err() != nil, errors.Is(err, stream.ErrShutdown):
			return nil
		case errors.Is(err, stream.ErrAgentRemoved):
			o.Logger.Info("ingest stopped: agent removed", "agent_id", o.AgentID)
			return err
		case err == nil:
			bo.Reset()
			continue
		}
		var ce errCommit
		if errors.As(err, &ce) || prog == nil {
			// Start again from what the store holds.
			prog = nil
			p.update(func(s *Stats) { s.Failures++ })
		}
		p.update(func(s *Stats) { s.Paused = true })
		wait := bo.Next()
		o.Logger.Warn("ingest paused", "agent_id", o.AgentID, "err", err.Error(), "wait", wait)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
	}
	return nil
}

// attempt loads the stored progress when needed, subscribes and ingests
// until something fails.
func (p *Pipeline) attempt(ctx context.Context, prog **progress) error {
	o := p.o
	if *prog == nil {
		st, err := o.Store.State(ctx, o.AgentID)
		if err != nil {
			return fmt.Errorf("load progress: %w", err)
		}
		*prog = newProgress(st)
	}
	feed, err := o.Source.Subscribe(ctx, (*prog).cursor)
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	defer feed.Close()
	p.update(func(s *Stats) { s.Paused = false })
	return p.consume(ctx, feed, *prog)
}

// consume reads the feed into batches and commits each. The pending batch
// is dropped when it returns: it is replayed from the stored cursor.
func (p *Pipeline) consume(ctx context.Context, feed Feed, prog *progress) error {
	o := p.o
	defer prog.reset()
	prog.unordered = false // the feed says so first when it is
	buf := make([]stream.Item, readItems)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	armed := false
	for {
		items := feed.ReadItems(buf)
		now := o.Now()
		for _, it := range items {
			prog.add(it, now)
			if len(prog.records) >= o.BatchRecords {
				if err := p.commit(ctx, prog); err != nil {
					return err
				}
			}
		}
		if prog.due() && now.Sub(prog.firstAt) >= o.BatchInterval {
			if err := p.commit(ctx, prog); err != nil {
				return err
			}
		}
		if len(items) > 0 {
			continue
		}
		if prog.due() && !armed {
			timer.Reset(o.BatchInterval - now.Sub(prog.firstAt))
			armed = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-feed.Done():
			// Read what the hub held before it ended, then stop.
			for items := feed.ReadItems(buf); len(items) > 0; items = feed.ReadItems(buf) {
				for _, it := range items {
					prog.add(it, now)
				}
			}
			if err := feed.Err(); errors.Is(err, stream.ErrAgentRemoved) || errors.Is(err, stream.ErrShutdown) {
				return err
			}
			if prog.due() {
				if err := p.commit(ctx, prog); err != nil {
					return err
				}
			}
			return fmt.Errorf("stream ended: %w", feed.Err())
		case <-feed.Wake():
		case <-timer.C:
			armed = false
		}
	}
}

// commit stores the pending batch in one transaction: sinks, then
// progress, cursor and gaps.
func (p *Pipeline) commit(ctx context.Context, prog *progress) error {
	o := p.o
	sb, b := prog.batch(o.AgentID)
	cctx, cancel := context.WithTimeout(ctx, o.CommitTimeout)
	defer cancel()
	start := time.Now()
	err := o.Store.Commit(cctx, sb, func(ctx context.Context, tx store.Tx) error {
		for _, s := range o.Sinks {
			if err := s.Apply(ctx, tx, b); err != nil {
				return fmt.Errorf("sink %s: %w", s.Name(), err)
			}
		}
		if o.BeforeCommit != nil {
			o.BeforeCommit(b)
		}
		return nil
	})
	took := time.Since(start)
	if err != nil {
		return errCommit{err}
	}
	if o.AfterCommit != nil {
		o.AfterCommit(b)
	}
	dups := prog.duplicates
	prog.duplicates = 0
	prog.committedBatch()
	p.update(func(s *Stats) {
		s.Batches++
		s.Records += int64(len(b.Records))
		s.Duplicates += dups
		s.Gaps += int64(len(b.Gaps))
		s.LastCommit = took
		s.MaxCommit = max(s.MaxCommit, took)
		s.TotalCommit += took
	})
	for _, g := range b.Gaps {
		o.Logger.Warn("ingest gap recorded", "agent_id", o.AgentID, "reason", g.Reason, "source", g.Source)
	}
	return nil
}

func (p *Pipeline) update(fn func(*Stats)) {
	p.mu.Lock()
	fn(&p.stats)
	p.mu.Unlock()
}

// Package harness runs the real server-side ingestion of one agent for
// the window-beyond-tail tests: the agent's shared hub, the ingest
// pipeline, the analytics summary sink and the coverage heartbeat, on a
// test store, all on a scaled clock so minutes of traffic take seconds.
// The tests and the crash-test helper use it; production code never does.
package harness

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	archivesink "github.com/hhftechnology/traefik-log-dashboard/server/internal/archive/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// InstallID is the install ID of every test store.
const InstallID = "0123456789abcdef0123456789abcdef"

// Clock is a scaled clock: Base at Real0, then Speed times faster than
// real time. The pipeline, the sink, the heartbeat and queries all read
// it, so a gap reported with unknown times is filed at the virtual time
// it was read, as it is in a live system.
//
// A clock from NewHeldClock stands at Base until Release, so a test can
// open its store and start ingestion, however slow the machine, before
// any virtual time passes.
type Clock struct {
	Base  time.Time
	Real0 time.Time
	Speed float64

	held     bool
	released atomic.Int64 // Unix nanoseconds of Release; 0 while held
}

// NewClock starts a clock at base now.
func NewClock(base time.Time, speed float64) *Clock {
	return &Clock{Base: base.UTC(), Real0: time.Now(), Speed: speed}
}

// NewHeldClock returns a clock that stands at base until Release.
func NewHeldClock(base time.Time, speed float64) *Clock {
	return &Clock{Base: base.UTC(), Speed: speed, held: true}
}

// Release starts a held clock from Base now. Later calls do nothing.
func (c *Clock) Release() {
	c.released.CompareAndSwap(0, time.Now().UnixNano())
}

// Now is the virtual time.
func (c *Clock) Now() time.Time {
	real0 := c.Real0
	if c.held {
		ns := c.released.Load()
		if ns == 0 {
			return c.Base
		}
		real0 = time.Unix(0, ns)
	}
	return c.Base.Add(time.Duration(float64(time.Since(real0)) * c.Speed)).UTC()
}

// Real is how long d of virtual time takes in real time.
func (c *Clock) Real(d time.Duration) time.Duration { return time.Duration(float64(d) / c.Speed) }

// WaitUntil sleeps until the virtual time reaches t or ctx ends.
func (c *Clock) WaitUntil(ctx context.Context, t time.Time) error {
	for {
		d := t.Sub(c.Now())
		if d <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(c.Real(d), 5*time.Millisecond)):
		}
	}
}

// OpenStore opens a SQLite store in dir, or a PostgreSQL store in schema
// of the server dsn names.
func OpenStore(ctx context.Context, engine, dir, dsn, schema string) (store.Store, error) {
	switch engine {
	case "sqlite":
		return sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: InstallID})
	case "postgres":
		return postgres.Open(ctx, postgres.Options{URL: dsn, Schema: schema, Dir: dir, InstallID: InstallID,
			MaxConns: 8, StartupTimeout: 30 * time.Second})
	}
	return nil, fmt.Errorf("unknown engine %q", engine)
}

// Options configure Start.
type Options struct {
	Store    store.Store
	AgentID  string
	AgentURL string
	Clock    *Clock
	// Archive turns the opt-in raw archive on and archives every batch
	// after the summaries, as the dashboard does.
	Archive bool
	// BatchInterval is in virtual time (default 5 s).
	BatchInterval time.Duration
	// BeforeCommit and AfterCommit are passed to the pipeline.
	BeforeCommit func(b *ingest.Batch)
	AfterCommit  func(b *ingest.Batch)
}

// Server is one agent's ingestion, running.
type Server struct {
	p      *ingest.Pipeline
	cancel context.CancelFunc
	wg     sync.WaitGroup
	hubs   *stream.Hubs
	done   chan struct{}
	err    error
}

// Start runs ingestion of the agent at o.AgentURL into o.Store until Stop.
func Start(o Options) (*Server, error) {
	if o.BatchInterval <= 0 {
		o.BatchInterval = 5 * time.Second
	}
	client, err := agentclient.New(o.AgentURL, "", agentclient.Options{ConnectTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	s := &Server{done: make(chan struct{})}
	// The hub's buffers hold as many seconds of traffic as in production:
	// with the clock Speed times faster, they hold Speed times the default
	// number of records. Otherwise a reader slowed by the race detector
	// falls behind and the hub drops records with a buffer_overflow gap, as
	// it is designed to.
	scale := int(math.Ceil(o.Clock.Speed))
	s.hubs = stream.NewHubs(stream.HubOptions{Done: s.done, MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
		ReplayEvents: stream.DefaultReplayEvents * scale, ReplayBytes: stream.DefaultReplayBytes * scale,
		BufferEvents: stream.DefaultBufferEvents * scale, BufferBytes: stream.DefaultBufferBytes * scale})
	// Coverage is written on the scaled clock, but store transactions take
	// real time: one slow commit on a loaded machine can last longer than
	// CoverageJoin of virtual time (4.5 s at x20) and split coverage
	// in two, which a live server only sees after 90 s. The join is scaled
	// with the clock so the test tolerates the same real stall a live
	// server does.
	sums := scaledJoin{Summaries: o.Store.Summaries(), speed: o.Clock.Speed}
	sinks := []ingest.Sink{&sink.Sink{Store: sums, Now: o.Clock.Now}}
	if o.Archive {
		svc, err := OpenArchive(context.Background(), o.Store, o.Clock.Now)
		if err != nil {
			return nil, err
		}
		on := true
		if _, err := svc.Update(context.Background(), archive.Patch{Enabled: &on}); err != nil {
			return nil, err
		}
		sinks = append(sinks, &archivesink.Sink{Svc: svc})
	}
	s.p = ingest.New(ingest.Options{
		AgentID: o.AgentID,
		Source:  ingest.HubSource{Hubs: s.hubs, Agent: &stream.Agent{ID: o.AgentID, Client: client}},
		Store:   o.Store.Ingest(),
		Sinks:   sinks,
		// The batch interval is measured on the scaled clock.
		BatchInterval: o.BatchInterval,
		MinBackoff:    20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
		Now:          o.Clock.Now,
		BeforeCommit: o.BeforeCommit,
		AfterCommit:  o.AfterCommit,
	})
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		if err := s.p.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.err = err
		}
	}()
	go func() {
		// The heartbeat records coverage every 5 s of virtual time, as the
		// server does every 30 s of real time.
		defer s.wg.Done()
		hb := sink.Heartbeat{Store: sums, Now: o.Clock.Now,
			Pipelines: func() []ingest.Stats { return []ingest.Stats{s.p.Stats()} }}
		t := time.NewTicker(o.Clock.Real(5 * time.Second))
		defer t.Stop()
		for {
			hb.Beat(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return s, nil
}

// scaledJoin records coverage with the join scaled by the clock's speed.
type scaledJoin struct {
	store.Summaries
	speed float64
}

func (s scaledJoin) join(d time.Duration) time.Duration {
	return time.Duration(float64(d) * max(s.speed, 1))
}

func (s scaledJoin) CoverTx(ctx context.Context, tx store.Tx, agentID string, at time.Time, join time.Duration) error {
	return s.Summaries.CoverTx(ctx, tx, agentID, at, s.join(join))
}

func (s scaledJoin) Cover(ctx context.Context, agentID string, at time.Time, join time.Duration) error {
	return s.Summaries.Cover(ctx, agentID, at, s.join(join))
}

// Stats are the pipeline's counters.
func (s *Server) Stats() ingest.Stats { return s.p.Stats() }

// Stop ends ingestion and returns the pipeline's error, if any.
func (s *Server) Stop() error {
	s.cancel()
	s.wg.Wait()
	close(s.done)
	s.hubs.Wait()
	return s.err
}

// OpenArchive returns the raw archive of st, started.
func OpenArchive(ctx context.Context, st store.Store, now func() time.Time) (*archive.Service, error) {
	svc := &archive.Service{Store: st.Archive(), Settings: &archive.SettingsStore{Store: st.Settings()}, Now: now}
	return svc, svc.Start(ctx)
}

// Page reads every archived record of agentID in [from, to) the way the
// API pages a search: pages of pageSize, each continued from the signed
// cursor of the one before, until no more follow. It returns the records
// and the number of pages.
func Page(ctx context.Context, svc *archive.Service, agentID string, from, to time.Time, pageSize int) ([]store.ArchiveRecord, int, error) {
	q := store.ArchiveQuery{AgentID: agentID, From: from, To: to, Limit: pageSize}
	key := archive.FilterKey(q)
	var out []store.ArchiveRecord
	for pages := 1; ; pages++ {
		recs, more, err := svc.Search(ctx, q)
		if err != nil {
			return nil, pages, err
		}
		out = append(out, recs...)
		if !more || len(recs) == 0 {
			return out, pages, nil
		}
		if err := svc.ParseCursor(svc.Cursor(agentID, key, recs[len(recs)-1]), key, &q); err != nil {
			return nil, pages, err
		}
	}
}

// Query reads one agent's summaries for [from, to) in buckets of width w,
// as the metrics API does, with now as the current time.
func Query(ctx context.Context, st store.Store, agentID string, from, to time.Time, w time.Duration, now func() time.Time) (analytics.Result, error) {
	svc := &analytics.Service{Summaries: st.Summaries(), Gaps: st.Ingest().Gaps, Now: now}
	return svc.Run(ctx, analytics.Query{AgentIDs: []string{agentID}, From: from, To: to, Bucket: w})
}

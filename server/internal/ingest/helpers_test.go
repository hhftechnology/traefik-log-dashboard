package ingest_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest/ingesttest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

const installID = "0123456789abcdef0123456789abcdef"

// location opens a store on one location; every call reopens it.
type location struct {
	engine string
	dir    string
	schema string
}

func (l location) open(t *testing.T) store.Store {
	t.Helper()
	ctx := context.Background()
	var s store.Store
	var err error
	switch l.engine {
	case "sqlite":
		s, err = sqlite.Open(ctx, sqlite.Options{Dir: l.dir, InstallID: installID})
	default:
		s, err = postgres.Open(ctx, postgres.Options{URL: pgtest.DSN(t), Schema: l.schema, Dir: l.dir,
			InstallID: installID, MaxConns: 8, StartupTimeout: 30 * time.Second})
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// each runs fn once per engine on a new location.
func each(t *testing.T, fn func(t *testing.T, loc location)) {
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		fn(t, location{engine: "sqlite", dir: t.TempDir()})
	})
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		fn(t, location{engine: "postgres", dir: t.TempDir(), schema: pgtest.Schema(t)})
	})
}

// hubs returns hubs that stop when the test ends.
func hubs(t *testing.T) *stream.Hubs {
	t.Helper()
	hs, _ := stoppableHubs(t)
	return hs
}

// stoppableHubs returns hubs with a function that stops them earlier. A hub
// outlives its last reader for a while and may reconnect to the agent, so a
// test that counts connections stops the hubs of an earlier run first.
func stoppableHubs(t *testing.T) (*stream.Hubs, func()) {
	t.Helper()
	done := make(chan struct{})
	hs := stream.NewHubs(stream.HubOptions{Done: done, MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond})
	stop := sync.OnceFunc(func() {
		close(done)
		hs.Wait()
	})
	t.Cleanup(stop)
	return hs, stop
}

// agent starts a synthetic agent and returns it with its hub view.
func agent(t *testing.T, id string, o ingesttest.AgentOptions) (*ingesttest.Agent, *stream.Agent) {
	t.Helper()
	a := ingesttest.NewAgent(o)
	t.Cleanup(a.Close)
	sa, err := a.StreamAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	return a, sa
}

// running is a pipeline started by start.
type running struct {
	p    *ingest.Pipeline
	stop func() error
	// ended closes when Run returns by itself; err is then its result.
	ended <-chan struct{}
	err   *error
}

// start runs a pipeline for agentID until stop or the end of the test.
func start(t *testing.T, o ingest.Options) running {
	t.Helper()
	if o.Sinks == nil {
		o.Sinks = []ingest.Sink{ingesttest.CountingSink{}}
	}
	if o.MinBackoff == 0 {
		o.MinBackoff, o.MaxBackoff = 20*time.Millisecond, 200*time.Millisecond
	}
	if o.BatchInterval == 0 {
		o.BatchInterval = 20 * time.Millisecond
	}
	p := ingest.New(o)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	var err error
	go func() {
		err = p.Run(ctx)
		close(ended)
	}()
	stop := func() error {
		cancel()
		<-ended
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return running{p: p, stop: stop, ended: ended, err: &err}
}

// committed waits until the pipeline has committed n new records.
func committed(t *testing.T, p *ingest.Pipeline, n int64) {
	t.Helper()
	if !ingesttest.WaitFor(context.Background(), 60*time.Second, func() bool { return p.Stats().Records >= n }) {
		t.Fatalf("pipeline committed %d records, want %d: %+v", p.Stats().Records, n, p.Stats())
	}
}

// exactly checks that records 1..want were applied once each.
func exactly(t *testing.T, s store.Store, agentID string, want int) {
	t.Helper()
	if _, err := ingesttest.Check(context.Background(), s.Ingest(), agentID, want); err != nil {
		t.Fatal(err)
	}
}

// flaky fails every call while down is set, as a database that is gone.
type flaky struct {
	store.Ingest
	down atomic.Bool
}

var errOutage = fmt.Errorf("%w: test outage", store.ErrUnavailable)

func (f *flaky) State(ctx context.Context, id string) (store.IngestState, error) {
	if f.down.Load() {
		return store.IngestState{}, errOutage
	}
	return f.Ingest.State(ctx, id)
}

func (f *flaky) Commit(ctx context.Context, b store.IngestBatch, apply func(context.Context, store.Tx) error) error {
	if f.down.Load() {
		return errOutage
	}
	return f.Ingest.Commit(ctx, b, apply)
}

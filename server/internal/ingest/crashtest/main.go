// Command crashtest ingests numbered records from a synthetic agent into a
// counting sink, for the kill tests. With -crash it stops at a chosen
// batch, before or after the commit, prints CRASHPOINT and waits to be
// killed. Without it, it runs until every record is committed, prints
// DONE and exits. It is built by the tests only.
//
// The PostgreSQL connection string comes from TLD_TEST_POSTGRES_DSN, never
// from the command line.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest/ingesttest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

const installID = "0123456789abcdef0123456789abcdef"

func main() {
	os.Exit(run())
}

func run() int {
	engine := flag.String("engine", "sqlite", "sqlite or postgres")
	dir := flag.String("dir", "", "state directory")
	schema := flag.String("schema", "", "PostgreSQL schema")
	records := flag.Int("records", 10000, "records the agent holds")
	crash := flag.String("crash", "", "before or after: stop at -batch, before or after its commit")
	batch := flag.Int("batch", 3, "the batch to stop at, from 1")
	flag.Parse()

	ctx := context.Background()
	var s store.Store
	var err error
	switch *engine {
	case "sqlite":
		s, err = sqlite.Open(ctx, sqlite.Options{Dir: *dir, InstallID: installID})
	case "postgres":
		s, err = postgres.Open(ctx, postgres.Options{URL: os.Getenv("TLD_TEST_POSTGRES_DSN"), Schema: *schema,
			Dir: *dir, InstallID: installID, StartupTimeout: 30 * time.Second})
	default:
		err = fmt.Errorf("unknown engine %q", *engine)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "open store:", err)
		return 2
	}
	defer func() { _ = s.Close() }()

	// Every resume replays 500 records the store already has.
	agent := ingesttest.NewAgent(ingesttest.AgentOptions{Total: *records, Overlap: 500, Chunk: 100, Pace: 2 * time.Millisecond})
	defer agent.Close()
	sa, err := agent.StreamAgent("agent-crash")
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent:", err)
		return 2
	}
	done := make(chan struct{})
	defer close(done)
	hubs := stream.NewHubs(stream.HubOptions{Done: done, ReplayEvents: 1 << 15, ReplayBytes: 64 << 20,
		BufferEvents: 1 << 14, BufferBytes: 32 << 20})

	batches := 0
	stop := func(where string) {
		fmt.Printf("CRASHPOINT %s committed=%d\n", where, batches)
		_ = os.Stdout.Sync()
		select {} // wait for SIGKILL
	}
	finished := make(chan struct{})
	p := ingest.New(ingest.Options{
		AgentID: "agent-crash",
		Source:  ingest.HubSource{Hubs: hubs, Agent: sa},
		Store:   s.Ingest(),
		Sinks:   []ingest.Sink{ingesttest.CountingSink{}},
		BeforeCommit: func(*ingest.Batch) {
			if *crash == "before" && batches+1 == *batch {
				stop("before-commit")
			}
		},
		AfterCommit: func(b *ingest.Batch) {
			batches++
			if *crash == "after" && batches == *batch {
				stop("after-commit")
			}
			for _, r := range b.Records {
				if n, _ := ingesttest.RecordNumber(r.Record); n == *records {
					close(finished)
				}
			}
		},
	})
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	go func() { _ = p.Run(ctx) }()
	select {
	case <-finished:
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr, "timed out before the last record")
		return 1
	}
	st := p.Stats()
	// The last batch's counters land just after AfterCommit returns.
	fmt.Printf("DONE batches=%d duplicates=%d gaps=%d max_commit=%s\n", batches, st.Duplicates, st.Gaps, st.MaxCommit)
	return 0
}

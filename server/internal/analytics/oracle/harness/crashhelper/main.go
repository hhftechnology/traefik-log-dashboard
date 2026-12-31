// Command crashhelper ingests one agent into the analytics summaries for
// the window-beyond-tail restart tests. After each commit it prints
// "COMMITTED <records>", the records this process has committed. With
// -crash it stops at the batch that takes it to -at records, before or
// after that batch's commit, prints CRASHPOINT and waits to be killed.
// Otherwise it runs until its standard input closes, then stops, closes
// the store and prints CLOSED. It is built by the tests only.
//
// The PostgreSQL connection string comes from TLD_TEST_POSTGRES_DSN, never
// from the command line.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/oracle/harness"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
)

func main() { os.Exit(run()) }

func run() int {
	engine := flag.String("engine", "sqlite", "sqlite or postgres")
	dir := flag.String("dir", "", "state directory")
	schema := flag.String("schema", "", "PostgreSQL schema")
	agentURL := flag.String("agent", "", "agent base URL")
	agentID := flag.String("agent-id", "agent-oracle", "agent ID")
	base := flag.String("base", "", "virtual time at -real0 (RFC 3339)")
	real0 := flag.Int64("real0", 0, "real time the clock started, Unix nanoseconds")
	speed := flag.Float64("speed", 1, "clock speed")
	crash := flag.String("crash", "", "before or after: stop at the batch that reaches -at records")
	at := flag.Int64("at", 0, "records committed at the crash point")
	withArchive := flag.Bool("archive", false, "turn the raw archive on")
	flag.Parse()

	b, err := time.Parse(time.RFC3339Nano, *base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "base:", err)
		return 2
	}
	clock := &harness.Clock{Base: b, Real0: time.Unix(0, *real0), Speed: *speed}
	ctx := context.Background()
	st, err := harness.OpenStore(ctx, *engine, *dir, os.Getenv("TLD_TEST_POSTGRES_DSN"), *schema)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open store:", err)
		return 2
	}

	var mu sync.Mutex
	say := func(format string, args ...any) {
		mu.Lock()
		fmt.Printf(format+"\n", args...)
		_ = os.Stdout.Sync()
		mu.Unlock()
	}
	var committed int64
	stop := func(where string) {
		say("CRASHPOINT %s committed=%d", where, committed)
		select {} // wait for SIGKILL
	}
	srv, err := harness.Start(harness.Options{
		Store: st, AgentID: *agentID, AgentURL: *agentURL, Clock: clock, Archive: *withArchive,
		BeforeCommit: func(b *ingest.Batch) {
			if *crash == "before" && committed < *at && committed+int64(len(b.Records)) >= *at {
				stop("before-commit")
			}
		},
		AfterCommit: func(b *ingest.Batch) {
			committed += int64(len(b.Records))
			say("COMMITTED %d", committed)
			if *crash == "after" && committed >= *at && committed-int64(len(b.Records)) < *at {
				stop("after-commit")
			}
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		return 2
	}
	_, _ = io.Copy(io.Discard, bufio.NewReader(os.Stdin))
	err = srv.Stop()
	if cerr := st.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "stop:", err)
		return 1
	}
	say("CLOSED")
	return 0
}

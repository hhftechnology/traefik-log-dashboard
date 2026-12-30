package analytics_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/oracle"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/oracle/fileagent"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/oracle/harness"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
)

const (
	windowAgent = "agent-oracle"
	// clockSpeed runs the five-minute window in about 15 s.
	clockSpeed = 20.0
	// v3's defaults (dashboard/server/config.ts, alerts/scheduler.ts): the
	// browser showed the last 1,000 records and the alert scheduler read
	// the last 5,000 lines.
	v3DisplayLimit   = 1_000
	v3AlertFetchLine = 5_000
	// crashAt is where the restart variants stop: inside minute two.
	crashAt = 12_000
)

var windowStart = time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)

// Rotation in the rotation variants starts at 10:02:15; in the gap variant
// the records of the next 10 s go to a file that is deleted unread.
var (
	rotateAt = windowStart.Add(2*time.Minute + 15*time.Second)
	resumeAt = rotateAt.Add(10 * time.Second)
)

var (
	helperOnce sync.Once
	helperBin  string
	helperErr  error
)

// crashHelper builds the restart helper once per test binary.
func crashHelper(t *testing.T) string {
	t.Helper()
	helperOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tld-oracle-")
		if err != nil {
			helperErr = err
			return
		}
		helperBin = filepath.Join(dir, "crashhelper")
		if out, err := exec.Command("go", "build", "-o", helperBin, "./oracle/harness/crashhelper").CombinedOutput(); err != nil {
			helperErr = fmt.Errorf("build crashhelper: %w\n%s", err, out)
		}
	})
	if helperErr != nil {
		t.Fatal(helperErr)
	}
	return helperBin
}

func TestMain(m *testing.M) {
	code := m.Run()
	if helperBin != "" {
		_ = os.RemoveAll(filepath.Dir(helperBin))
	}
	os.Exit(code)
}

// fromResult puts what the server reports for a window in the oracle's
// form. A list that overflowed shows as an extra key, so it never passes
// for exact.
func fromResult(res analytics.Result) oracle.Totals {
	t := oracle.Totals{Statuses: map[int]int64{}, Services: map[string]int64{}, Minutes: map[time.Time]int64{}}
	for _, b := range res.Buckets {
		if b.Summary != nil {
			t.Minutes[b.Start] = b.Summary.Requests
		}
	}
	if res.Total != nil {
		fill(&t, res.Total)
	}
	return t
}

func fill(t *oracle.Totals, s *analytics.Summary) {
	t.Requests = s.Requests
	t.Errors4xx, t.Errors5xx = s.Errors4xx(), s.Errors5xx()
	for k, n := range s.StatusCodes.Items {
		code, err := strconv.Atoi(k)
		if err != nil {
			code = -1
		}
		t.Statuses[code] += n
	}
	if s.StatusCodes.Other > 0 {
		t.Statuses[-2] += s.StatusCodes.Other
	}
	maps.Copy(t.Services, s.Services.Items)
	if s.Services.Other > 0 {
		t.Services["(overflow)"] = s.Services.Other
	}
	t.RequestBytes, t.ResponseBytes = s.RequestBytes, s.ResponseBytes
	t.P95, _ = s.Latency.Quantile(0.95)
	t.P99, _ = s.Latency.Quantile(0.99)
}

// summarized is what the server's summary code makes of events, without
// the pipeline or a store: each minute of the window that has records,
// and their merge.
func summarized(events []oracle.Event, from, to time.Time) oracle.Totals {
	recs := make([]ingest.Record, len(events))
	for i, e := range events {
		recs[i] = ingest.Record{Offset: int64(i + 1), Record: bytes.TrimSuffix(e.Line(), []byte("\n"))}
	}
	t := oracle.Totals{Statuses: map[int]int64{}, Services: map[string]int64{}, Minutes: map[time.Time]int64{}}
	total := analytics.NewSummary()
	for m, s := range sink.Summarize(recs, from) {
		if m.Before(from) || !m.Before(to) {
			continue
		}
		t.Minutes[m] = s.Requests
		total.Merge(s)
	}
	fill(&t, total)
	return t
}

func windowEvents() (events []oracle.Event, from, to time.Time) {
	spec := oracle.WindowSpec(windowStart)
	from, to = spec.Window()
	return oracle.Generate(spec), from, to
}

// TestOracleMatchesSummaries is the control for the negative tests: the
// server's summaries of the whole sequence agree with the oracle.
func TestOracleMatchesSummaries(t *testing.T) {
	events, from, to := windowEvents()
	if d := oracle.Diff(oracle.Expected(events, from, to), summarized(events, from, to), analytics.RelativeError); len(d) > 0 {
		t.Fatalf("summaries disagree with the oracle:\n%s", strings.Join(d, "\n"))
	}
}

// The three negative tests: the comparison fails for one dropped record,
// one record counted twice and one missing minute.
func TestOracleDetectsDroppedEvent(t *testing.T) {
	events, from, to := windowEvents()
	got := summarized(oracle.Without(events, map[int]bool{12_345: true}), from, to)
	mustDiffer(t, oracle.Expected(events, from, to), got, "requests: got 29999, want 30000")
}

func TestOracleDetectsDuplicateEvent(t *testing.T) {
	events, from, to := windowEvents()
	got := summarized(append(slices.Clone(events), events[777]), from, to)
	mustDiffer(t, oracle.Expected(events, from, to), got, "requests: got 30001, want 30000")
}

func TestOracleDetectsMissingInterval(t *testing.T) {
	events, from, to := windowEvents()
	missing := windowStart.Add(3 * time.Minute)
	var kept []oracle.Event
	for _, e := range events {
		if !e.Time.Truncate(time.Minute).Equal(missing) {
			kept = append(kept, e)
		}
	}
	got := summarized(kept, from, to)
	if _, ok := got.Minutes[missing]; ok {
		t.Fatal("the minute meant to be missing has a summary")
	}
	mustDiffer(t, oracle.Expected(events, from, to), got, "minute 10:03: missing, want 6000 requests")
}

func mustDiffer(t *testing.T, want, got oracle.Totals, line string) {
	t.Helper()
	d := oracle.Diff(want, got, analytics.RelativeError)
	if !slices.Contains(d, line) {
		t.Fatalf("the oracle did not report %q; it reported:\n%s", line, strings.Join(d, "\n"))
	}
	t.Logf("detected: %s", strings.Join(d, "; "))
}

// variant is one way the window is ingested.
type variant struct {
	name   string
	crash  string // "", "before" or "after" a progress commit
	rotate string // "", "follow" (rotated file read to the end) or "gap" (deleted unread)
}

var variants = []variant{
	{name: "steady"},
	{name: "kill-before-commit", crash: "before"},
	{name: "kill-after-commit", crash: "after"},
	{name: "rotation", rotate: "follow"},
	{name: "rotation-gap", rotate: "gap"},
}

// TestWindowBeyondTail: 30,000 records in five minutes across 17
// services, errors only in minute one, written to an access log that a
// synthetic agent follows and the real pipeline ingests. The server's
// totals for the window equal the oracle's, whatever any display limit,
// across SIGKILL before and after a progress commit and across rotation;
// records lost to a rotated file deleted unread leave their minute
// marked incomplete, never complete or zero. Closes #223 and #188 on the
// server side.
//
// The engines run one after the other, not in parallel: under the race
// detector one run uses about one and a half cores, and two at once can
// starve timing tests of other packages that run beside it.
func TestWindowBeyondTail(t *testing.T) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			for _, v := range variants {
				t.Run(v.name, func(t *testing.T) { runWindow(t, engine, v) })
			}
		})
	}
}

func runWindow(t *testing.T, engine string, v variant) {
	began := time.Now()
	ctx := context.Background()
	events, from, to := windowEvents()
	dir := t.TempDir()
	var dsn, schema string
	if engine == "postgres" {
		dsn, schema = pgtest.DSN(t), pgtest.Schema(t)
	}
	var bin string
	if v.crash != "" {
		bin = crashHelper(t)
	}
	logPath := filepath.Join(t.TempDir(), "access.log")
	agent := fileagent.New(logPath, fileagent.Options{Overlap: 50})
	t.Cleanup(agent.Close)
	var clock *harness.Clock

	var st store.Store
	var srv *harness.Server
	var first, second *child
	if v.crash == "" {
		// The clock stands still until ingestion has recorded its first
		// coverage, so a slow store open or a busy machine cannot push the
		// start of ingestion past 10:00 and leave the first minute only
		// partly covered.
		clock = harness.NewHeldClock(windowStart.Add(-30*time.Second), clockSpeed)
		var err error
		if st, err = harness.OpenStore(ctx, engine, dir, dsn, schema); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		if srv, err = harness.Start(harness.Options{Store: st, AgentID: windowAgent, AgentURL: agent.URL(), Clock: clock, Archive: true}); err != nil {
			t.Fatal(err)
		}
		waitCovered(t, st, clock.Base)
		clock.Release()
	} else {
		clock = harness.NewClock(windowStart.Add(-30*time.Second), clockSpeed)
		first = startChild(t, bin, childArgs(engine, dir, schema, agent.URL(), clock, "-crash", v.crash, "-at", strconv.Itoa(crashAt))...)
	}

	type written struct {
		lost map[int]bool
		err  error
	}
	wrote := make(chan written, 1)
	go func() {
		lost, err := writeLog(ctx, logPath, agent, clock, events, v.rotate)
		wrote <- written{lost, err}
	}()

	var before int64 // records the killed process committed
	if first != nil {
		select {
		case <-first.crashed:
		case <-first.exited:
			t.Fatalf("the helper ended before its crash point:\n%s", first.stderr())
		case <-time.After(2 * time.Minute):
			t.Fatal("the helper never reached its crash point")
		}
		if err := first.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		<-first.exited
		_ = first.cmd.Wait()
		before = first.committed.Load()
		t.Logf("killed %s a progress commit at %s with %d records committed", v.crash, clock.Now().Format("15:04:05"), before)
		second = startChild(t, bin, childArgs(engine, dir, schema, agent.URL(), clock)...)
	}

	w := <-wrote
	if w.err != nil {
		t.Fatal(w.err)
	}
	want := int64(len(events) - len(w.lost))
	committed := func() int64 {
		if srv != nil {
			return srv.Stats().Records
		}
		return before + second.committed.Load()
	}
	deadline := time.Now().Add(time.Minute)
	for committed() < want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// Let the last minute settle and the heartbeat cover it.
	if err := clock.WaitUntil(ctx, events[len(events)-1].Time.Add(15*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := committed(); got != want {
		stats := ""
		if srv != nil {
			stats = fmt.Sprintf("; pipeline %+v", srv.Stats())
		}
		t.Fatalf("committed %d records, want %d (agent read %d, agent gaps %d, stream opens %d%s)",
			got, want, agent.Records(), agent.Gaps(), agent.Opens(), stats)
	}
	if srv != nil {
		if err := srv.Stop(); err != nil {
			t.Fatal(err)
		}
	} else {
		second.stop(t)
		var err error
		if st, err = harness.OpenStore(ctx, engine, dir, dsn, schema); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
	}
	if err := agent.Err(); err != nil {
		t.Fatalf("agent: %v", err)
	}
	checkWindow(t, st, v, events, w.lost, clock, from, to)
	checkArchive(t, st, events, w.lost, clock, from, to)
	if v.name == "steady" {
		checkV3Tail(t, logPath, events, from, to)
	}
	t.Logf("run time %s (clock x%.0f)", time.Since(began).Round(time.Millisecond), clockSpeed)
}

// waitCovered waits until ingestion has recorded coverage at at.
func waitCovered(t *testing.T, st store.Store, at time.Time) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		spans, err := st.Summaries().Coverage(ctx, []string{windowAgent}, at.Add(-time.Minute), at.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		for _, sp := range spans {
			if !sp.From.After(at) && !sp.To.Before(at) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("ingestion recorded no coverage at %s", at.Format("15:04:05"))
}

// checkWindow compares the server's report of the window with the oracle.
func checkWindow(t *testing.T, st store.Store, v variant, events []oracle.Event, lost map[int]bool, clock *harness.Clock, from, to time.Time) {
	t.Helper()
	ctx := context.Background()
	want := oracle.Expected(oracle.Without(events, lost), from, to)
	res, err := harness.Query(ctx, st, windowAgent, from, to, time.Minute, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	got := fromResult(res)
	if d := oracle.Diff(want, got, analytics.RelativeError); len(d) > 0 {
		t.Errorf("server totals differ from the oracle (stop condition: record and hand to the owning packet):\n%s", strings.Join(d, "\n"))
	}
	// One five-minute bucket reports the same totals.
	res5, err := harness.Query(ctx, st, windowAgent, from, to, 5*time.Minute, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	got5 := fromResult(res5)
	got5.Minutes = got.Minutes
	if d := oracle.Diff(want, got5, analytics.RelativeError); len(d) > 0 {
		t.Errorf("five-minute bucket differs from the oracle:\n%s", strings.Join(d, "\n"))
	}
	// #188: 17 services in the window and in every minute.
	for _, b := range res.Buckets {
		if b.Summary == nil || len(b.Summary.Services.Items) != 17 || b.Summary.Services.Other != 0 {
			t.Errorf("minute %s: services %v, want 17 exact", b.Start.Format("15:04"), b.Summary)
		}
	}

	gaps, err := st.Ingest().Gaps(ctx, windowAgent)
	if err != nil {
		t.Fatal(err)
	}
	var states []string
	for _, b := range res.Buckets {
		states = append(states, fmt.Sprintf("%s=%s", b.Start.Format("15:04"), map[bool]string{true: "complete", false: "incomplete"}[b.Complete]))
	}
	switch v.rotate {
	case "gap":
		if len(gaps) != 1 || gaps[0].Reason != "rotated" {
			t.Fatalf("gaps %+v, want one rotated gap", gaps)
		}
		lostMinute := rotateAt.Truncate(time.Minute)
		for _, b := range res.Buckets {
			if b.Start.Equal(lostMinute) && (b.Complete || b.Summary == nil || b.Summary.Requests == 0) {
				t.Errorf("minute %s lost %d records: complete=%v summary=%v, want incomplete with its other records",
					lostMinute.Format("15:04"), len(lost), b.Complete, b.Summary != nil)
			}
		}
		if res.Complete {
			t.Error("the window reads complete although records were lost")
		}
		t.Logf("gap recorded from %s to %s; %d records lost from %s to %s", gaps[0].FirstAt.Format("15:04:05.000"),
			gaps[0].LastAt.Format("15:04:05.000"), len(lost),
			rotateAt.Format("15:04:05"), resumeAt.Format("15:04:05"))
	default:
		if len(gaps) != 0 {
			t.Fatalf("gaps %+v, want none", gaps)
		}
		if v.crash == "" && !res.Complete {
			spans, _ := st.Summaries().Coverage(ctx, []string{windowAgent}, from, to.Add(analytics.Settle))
			var cov []string
			for _, sp := range spans {
				cov = append(cov, sp.From.Format("15:04:05.000")+"-"+sp.To.Format("15:04:05.000"))
			}
			t.Errorf("the window reads incomplete: %s; coverage %s", strings.Join(states, " "), strings.Join(cov, ", "))
		}
	}
	t.Logf("buckets: %s", strings.Join(states, " "))
	t.Logf("expected vs actual:\n%s", table(want, got))
}

// checkArchive is #223 on the server side: with the raw archive on,
// paging through the window with the search cursor, 1,000 records a page
// (v3's display limit), reaches every ingested record exactly once.
func checkArchive(t *testing.T, st store.Store, events []oracle.Event, lost map[int]bool, clock *harness.Clock, from, to time.Time) {
	t.Helper()
	ctx := context.Background()
	svc, err := harness.OpenArchive(ctx, st, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	recs, pages, err := harness.Page(ctx, svc, windowAgent, from, to, v3DisplayLimit)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int64]bool{}
	var seen []oracle.Event
	for _, r := range recs {
		if ids[r.ID] {
			t.Fatalf("archived record %d returned twice", r.ID)
		}
		ids[r.ID] = true
		if r.Status == nil || r.DurationMs == nil || r.SizeBytes == nil {
			t.Fatalf("archived record %d lacks status, duration or size", r.ID)
		}
		seen = append(seen, oracle.Event{Time: r.Time, Service: r.Service, Path: r.Path, Status: int(*r.Status),
			DurationMs: *r.DurationMs, ResponseBytes: *r.SizeBytes})
	}
	want := oracle.Expected(oracle.Without(events, lost), from, to)
	got := oracle.Expected(seen, from, to)
	got.RequestBytes = want.RequestBytes // the archive keeps no request size
	if d := oracle.Diff(want, got, 0); len(d) > 0 {
		t.Errorf("paging the archive differs from the oracle:\n%s", strings.Join(d, "\n"))
	}
	t.Logf("#223: %d pages of at most %d reached %d archived records of %d, each once", pages, v3DisplayLimit, len(recs), want.Requests)
}

// table is the evidence table of a window.
func table(want, got oracle.Totals) string {
	var b strings.Builder
	row := func(name string, w, g any) { fmt.Fprintf(&b, "| %-17s | %12v | %12v |\n", name, w, g) }
	row("field", "expected", "actual")
	row("requests", want.Requests, got.Requests)
	row("4xx errors", want.Errors4xx, got.Errors4xx)
	row("5xx errors", want.Errors5xx, got.Errors5xx)
	row("error rate", fmt.Sprintf("%.5f", want.ErrorRate()), fmt.Sprintf("%.5f", got.ErrorRate()))
	row("active services", len(want.Services), len(got.Services))
	row("status codes", len(want.Statuses), len(got.Statuses))
	row("request bytes", want.RequestBytes, got.RequestBytes)
	row("response bytes", want.ResponseBytes, got.ResponseBytes)
	row("p95 ms", want.P95, fmt.Sprintf("%.1f", got.P95))
	row("p99 ms", want.P99, fmt.Sprintf("%.1f", got.P99))
	for _, m := range slices.SortedFunc(maps.Keys(want.Minutes), time.Time.Compare) {
		row("minute "+m.Format("15:04"), want.Minutes[m], got.Minutes[m])
	}
	return b.String()
}

// checkV3Tail reproduces the original defect: v3 computed alert totals
// from the last 5,000 lines of the log and the browser from the last
// 1,000 records. Both miss the window, and the oracle says so.
func checkV3Tail(t *testing.T, logPath string, events []oracle.Event, from, to time.Time) {
	t.Helper()
	want := oracle.Expected(events, from, to)
	for _, n := range []int{v3AlertFetchLine, v3DisplayLimit} {
		lines, err := lastLines(logPath, n)
		if err != nil {
			t.Fatal(err)
		}
		v3 := oracle.Expected(v3View(t, lines), from, to)
		d := oracle.Diff(want, v3, analytics.RelativeError)
		if len(d) == 0 {
			t.Fatalf("the last %d lines agree with the oracle; the window no longer goes beyond the tail", n)
		}
		t.Logf("v3-style last %d lines: requests %d of %d, 4xx %d of %d, 5xx %d of %d, services %d of %d; the oracle reports %d differences, first: %s",
			n, v3.Requests, want.Requests, v3.Errors4xx, want.Errors4xx, v3.Errors5xx, want.Errors5xx,
			len(v3.Services), len(want.Services), len(d), d[0])
	}
}

// v3View reads log lines the way any reader would, without the analytics
// code.
func v3View(t *testing.T, lines [][]byte) []oracle.Event {
	t.Helper()
	var out []oracle.Event
	for _, l := range lines {
		var r struct {
			Timestamp              time.Time `json:"timestamp"`
			RequestPath            string    `json:"requestPath"`
			DownstreamStatus       int       `json:"downstreamStatus"`
			DurationMs             int64     `json:"durationMs"`
			RequestContentBytes    int64     `json:"requestContentBytes"`
			DownstreamContentBytes int64     `json:"downstreamContentBytes"`
			ServiceName            string    `json:"serviceName"`
		}
		if err := json.Unmarshal(l, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, oracle.Event{Time: r.Timestamp.UTC(), Service: r.ServiceName, Path: r.RequestPath,
			Status: r.DownstreamStatus, DurationMs: r.DurationMs, RequestBytes: r.RequestContentBytes, ResponseBytes: r.DownstreamContentBytes})
	}
	return out
}

func lastLines(path string, n int) ([][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	return lines[max(0, len(lines)-n):], nil
}

// writeLog appends each event to the access log once the clock reaches
// its time. In the rotation variants it rotates the log at rotateAt: in
// "follow" the rotated file is deleted once the agent has finished it; in
// "gap" the agent is paused, the records up to resumeAt go to the old
// file, and the old file is deleted before the agent reads them. It
// returns the numbers of the records lost that way.
func writeLog(ctx context.Context, path string, agent *fileagent.Agent, clock *harness.Clock, events []oracle.Event, rotate string) (map[int]bool, error) {
	open := func() (*os.File, error) { return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644) }
	f, err := open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var buf bytes.Buffer
	flush := func() error {
		_, err := f.Write(buf.Bytes())
		buf.Reset()
		return err
	}
	reopen := func() error {
		if err := f.Close(); err != nil {
			return err
		}
		f, err = open()
		return err
	}
	waitFor := func(cond func() bool) error {
		deadline := time.Now().Add(30 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out at %s: agent read %d records, generation %d", clock.Now().Format("15:04:05"), agent.Records(), agent.Generation())
			}
			time.Sleep(time.Millisecond)
		}
		return nil
	}
	const (
		before = iota
		paused
		after
	)
	lost := map[int]bool{}
	state, removeRotated := before, false
	for i := 0; i < len(events); {
		now := clock.Now()
		for i < len(events) && !events[i].Time.After(now) {
			e := events[i]
			if rotate != "" && state == before && !e.Time.Before(rotateAt) {
				if err := flush(); err != nil {
					return nil, err
				}
				switch rotate {
				case "follow":
					if err := os.Rename(path, path+".1"); err != nil {
						return nil, err
					}
					if err := reopen(); err != nil {
						return nil, err
					}
					removeRotated, state = true, after
				case "gap":
					written := i
					if err := waitFor(func() bool { return agent.Records() == written }); err != nil {
						return nil, err
					}
					agent.Pause()
					state = paused
				}
			}
			if state == paused && !e.Time.Before(resumeAt) {
				if err := flush(); err != nil {
					return nil, err
				}
				// The new file is made before the old one is deleted, so
				// it cannot reuse the old file's inode.
				if err := os.Rename(path, path+".1"); err != nil {
					return nil, err
				}
				if err := reopen(); err != nil {
					return nil, err
				}
				if err := os.Remove(path + ".1"); err != nil {
					return nil, err
				}
				agent.Resume()
				state = after
			}
			if state == paused {
				lost[e.N] = true
			}
			buf.Write(e.Line())
			i++
		}
		if err := flush(); err != nil {
			return nil, err
		}
		if removeRotated && agent.Generation() >= 2 {
			if err := os.Remove(path + ".1"); err != nil {
				return nil, err
			}
			removeRotated = false
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	if removeRotated {
		if err := waitFor(func() bool { return agent.Generation() >= 2 }); err != nil {
			return nil, err
		}
		if err := os.Remove(path + ".1"); err != nil {
			return nil, err
		}
	}
	return lost, nil
}

// child is a running crash-test helper.
type child struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	committed atomic.Int64
	crashed   chan struct{}
	closed    chan struct{}
	exited    chan struct{}
	errBuf    *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (c *child) stderr() string {
	c.errBuf.mu.Lock()
	defer c.errBuf.mu.Unlock()
	return c.errBuf.b.String()
}

func childArgs(engine, dir, schema, agentURL string, clock *harness.Clock, extra ...string) []string {
	return append([]string{"-engine", engine, "-dir", dir, "-schema", schema, "-agent", agentURL, "-agent-id", windowAgent,
		"-base", clock.Base.Format(time.RFC3339Nano), "-real0", strconv.FormatInt(clock.Real0.UnixNano(), 10),
		"-speed", strconv.FormatFloat(clock.Speed, 'f', -1, 64), "-archive"}, extra...)
}

// startChild runs the helper; the PostgreSQL DSN reaches it through the
// environment the test runs with.
func startChild(t *testing.T, bin string, args ...string) *child {
	t.Helper()
	c := &child{cmd: exec.Command(bin, args...), crashed: make(chan struct{}), closed: make(chan struct{}),
		exited: make(chan struct{}), errBuf: &syncBuffer{}}
	c.cmd.Stderr = c.errBuf
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if c.stdin, err = c.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(c.exited)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "COMMITTED "):
				if n, err := strconv.ParseInt(strings.TrimPrefix(line, "COMMITTED "), 10, 64); err == nil {
					c.committed.Store(n)
				}
			case strings.HasPrefix(line, "CRASHPOINT"):
				close(c.crashed)
			case line == "CLOSED":
				close(c.closed)
			}
		}
	}()
	t.Cleanup(func() {
		select {
		case <-c.exited:
		default:
			_ = c.cmd.Process.Kill()
			<-c.exited
			_ = c.cmd.Wait()
		}
	})
	return c
}

// stop closes the helper's input and waits for it to close its store.
func (c *child) stop(t *testing.T) {
	t.Helper()
	_ = c.stdin.Close()
	select {
	case <-c.closed:
	case <-time.After(time.Minute):
		t.Fatalf("the helper did not stop:\n%s", c.stderr())
	}
	<-c.exited
	if err := c.cmd.Wait(); err != nil {
		t.Fatalf("helper: %v\n%s", err, c.stderr())
	}
}

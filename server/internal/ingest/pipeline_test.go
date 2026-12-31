package ingest_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest/ingesttest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// #91: records replayed after a restart are skipped, so totals stay exact.
func TestIngestReplayNoDoubleCount(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 3000, Overlap: 800})
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 3000)
		if err := r.stop(); err != nil {
			t.Fatal(err)
		}
		// The agent replays the last 800 records on resume.
		a.Append(1000)
		r2 := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		committed(t, r2.p, 1000)
		exactly(t, s, "agent-001", 4000)
		if d := r2.p.Stats().Duplicates; d != 800 {
			t.Fatalf("replayed records skipped = %d, want 800", d)
		}
		st, err := s.Ingest().State(context.Background(), "agent-001")
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Progress) != 1 || st.Progress[0].Offset != 4000*100 || st.Progress[0].Seq != 4000 || st.Cursor == "" {
			t.Fatalf("stored state = %+v, want one source at record 4000", st)
		}
		stats := r.p.Stats()
		t.Logf("%s: %d batches, average commit %s, max %s", loc.engine, stats.Batches,
			stats.TotalCommit/time.Duration(max(stats.Batches, 1)), stats.MaxCommit)
	})
}

// Ingestion needs no reader: the durable subscriber alone opens the hub.
func TestIngestRunsWithoutBrowsers(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 250})
		hs := hubs(t)
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hs, Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 250)
		a.Append(250)
		committed(t, r.p, 500)
		exactly(t, s, "agent-001", 500)
		stats := hs.Stats()
		if len(stats) != 1 || stats[0].Subscribers != 1 {
			t.Fatalf("hub stats = %+v, want one hub with only the ingest subscriber", stats)
		}
	})
}

// An agent that no longer knows the stored cursor gets a cursor_expired
// gap in ingest_gaps, and ingestion goes on.
func TestGapRecordedOnCursorExpired(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 500})
		hs, stopHubs := stoppableHubs(t)
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hs, Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 500)
		_ = r.stop()
		stopHubs()
		before, err := s.Ingest().State(context.Background(), "agent-001")
		if err != nil {
			t.Fatal(err)
		}
		a.Reset() // the agent's state was replaced; it now starts at its live end
		opened := a.Opens()
		r2 := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		// Refused with the old cursor, then opened without one.
		if !ingesttest.WaitFor(context.Background(), 60*time.Second, func() bool { return a.Opens() == opened+2 }) {
			t.Fatal("the stream was not opened again")
		}
		a.Append(200)
		committed(t, r2.p, 200)
		exactly(t, s, "agent-001", 700)
		gaps, err := s.Ingest().Gaps(context.Background(), "agent-001")
		if err != nil {
			t.Fatal(err)
		}
		if len(gaps) != 1 || gaps[0].Reason != store.GapCursorExpired || gaps[0].FromCursor != before.Cursor ||
			gaps[0].ToCursor == "" || gaps[0].FirstAt.IsZero() {
			t.Fatalf("gaps = %+v, want one cursor_expired gap from %q", gaps, before.Cursor)
		}
	})
}

// An agent whose log moved keeps its cursors but not the place they name,
// and counts generations from 1 again, below the stored one. Its new
// records are counted all the same, once, also after another restart.
func TestExpiredPlaceCountsNewRecords(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 500})
		a.SetGeneration(4)
		run := func() (running, func()) {
			hs, stopHubs := stoppableHubs(t)
			r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hs, Agent: sa}, Store: s.Ingest()})
			return r, func() { _ = r.stop(); stopHubs() }
		}
		r, stop := run()
		committed(t, r.p, 500)
		stop()
		a.Expire()
		opened := a.Opens()
		r, stop = run()
		if !ingesttest.WaitFor(context.Background(), 60*time.Second, func() bool { return a.Opens() == opened+1 }) {
			t.Fatal("the stream was not opened again")
		}
		a.Append(200)
		committed(t, r.p, 200)
		stop()
		a.Append(50)
		r, _ = run()
		committed(t, r.p, 50)
		exactly(t, s, "agent-001", 750)
		gaps, err := s.Ingest().Gaps(context.Background(), "agent-001")
		if err != nil || len(gaps) != 1 || gaps[0].Reason != store.GapCursorExpired {
			t.Fatalf("gaps = %+v, %v; want one cursor_expired gap", gaps, err)
		}
	})
}

// A dashboard that refused such records earlier stored the agent's newer
// cursor beside the old generation. It counts again from there.
func TestStuckGenerationRecovers(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 500})
		a.SetGeneration(4)
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 500)
		_ = r.stop()
		a.SetGeneration(1)
		a.Append(100)
		r = start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 100)
		exactly(t, s, "agent-001", 600)
	})
}

// Each agent has its own pipeline, progress and failures.
func TestIngestPerAgentIndependent(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		hs := hubs(t)
		a1, sa1 := agent(t, "agent-001", ingesttest.AgentOptions{Total: 400})
		a2, sa2 := agent(t, "agent-002", ingesttest.AgentOptions{Total: 300})
		m := ingest.NewManager(context.Background(), ingest.ManagerOptions{Store: s.Ingest(),
			Sinks: []ingest.Sink{ingesttest.CountingSink{}}, BatchInterval: 20 * time.Millisecond})
		t.Cleanup(func() { m.Stop("agent-001"); m.Stop("agent-002"); m.Wait() })
		m.Start("agent-001", ingest.HubSource{Hubs: hs, Agent: sa1})
		m.Start("agent-002", ingest.HubSource{Hubs: hs, Agent: sa2})
		waitStats := func(id string, n int64) {
			t.Helper()
			ok := ingesttest.WaitFor(context.Background(), 60*time.Second, func() bool {
				for _, st := range m.Stats() {
					if st.AgentID == id && st.Records >= n {
						return true
					}
				}
				return false
			})
			if !ok {
				t.Fatalf("%s did not reach %d records: %+v", id, n, m.Stats())
			}
		}
		waitStats("agent-001", 400)
		waitStats("agent-002", 300)
		// One agent going away leaves the other ingesting.
		a2.Close()
		a1.Append(100)
		waitStats("agent-001", 500)
		exactly(t, s, "agent-001", 500)
		exactly(t, s, "agent-002", 300)
		if got := m.Running(); !slices.Equal(got, []string{"agent-001", "agent-002"}) {
			t.Fatalf("running = %v, want both: an unreachable agent keeps its pipeline", got)
		}
	})
}

// While the store is down the pipeline pauses, live readers keep their
// stream, and ingestion resumes from the stored progress without loss or
// double counting.
func TestStoreOutageIngestPausesAndResumes(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 300})
		hs := hubs(t)
		f := &flaky{Ingest: s.Ingest()}
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hs, Agent: sa}, Store: f})
		committed(t, r.p, 300)

		viewer, err := hs.Subscribe(context.Background(), sa, stream.SubscribeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer viewer.Close()
		f.down.Store(true)
		a.Append(200)
		// The viewer gets the new records while nothing can be stored.
		seen := 0
		buf := make([]stream.Item, 64)
		ok := ingesttest.WaitFor(context.Background(), 30*time.Second, func() bool {
			for _, it := range viewer.ReadItems(buf) {
				if it.Kind == stream.ItemRecord {
					seen++
				}
			}
			return seen >= 200
		})
		if !ok {
			t.Fatalf("viewer saw %d of 200 records during the outage", seen)
		}
		if !ingesttest.WaitFor(context.Background(), 10*time.Second, func() bool { return r.p.Stats().Paused }) {
			t.Fatalf("pipeline did not pause: %+v", r.p.Stats())
		}
		if got := r.p.Stats().Records; got != 300 {
			t.Fatalf("records committed during the outage: %d, want 300", got)
		}
		f.down.Store(false)
		committed(t, r.p, 500)
		exactly(t, s, "agent-001", 500)
		gaps, err := s.Ingest().Gaps(context.Background(), "agent-001")
		if err != nil || len(gaps) != 0 {
			t.Fatalf("gaps = %+v, %v: the outage resumed inside the hub's replay window", gaps, err)
		}
		if st := r.p.Stats(); st.Failures == 0 || st.Paused {
			t.Fatalf("stats = %+v, want failures counted and not paused", st)
		}
	})
}

// #159 (server part): ingested records and their progress survive a
// restart of the dashboard and its store, and ingestion resumes from the
// stored agent cursor instead of the agent's live end.
func TestRecentRecordsSurviveRestart(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		a, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 600})
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 600)
		_ = r.stop()
		want, err := s.Ingest().State(context.Background(), "agent-001")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		a.Append(150) // written while the dashboard was down
		s = loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		got, err := s.Ingest().State(context.Background(), "agent-001")
		if err != nil {
			t.Fatal(err)
		}
		if got.Cursor != want.Cursor || len(got.Progress) != 1 || got.Progress[0].Seq != 600 {
			t.Fatalf("state after restart = %+v, want %+v", got, want)
		}
		exactly(t, s, "agent-001", 600)
		r2 := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hubs(t), Agent: sa}, Store: s.Ingest()})
		committed(t, r2.p, 150)
		exactly(t, s, "agent-001", 750)
	})
}

// Removing an agent ends its pipeline, through the hub or the manager.
func TestAgentRemovedStopsPipeline(t *testing.T) {
	each(t, func(t *testing.T, loc location) {
		s := loc.open(t)
		t.Cleanup(func() { _ = s.Close() })
		hs := hubs(t)
		_, sa := agent(t, "agent-001", ingesttest.AgentOptions{Total: 100})
		r := start(t, ingest.Options{AgentID: "agent-001", Source: ingest.HubSource{Hubs: hs, Agent: sa}, Store: s.Ingest()})
		committed(t, r.p, 100)
		hs.RemoveAgent("agent-001")
		select {
		case <-r.ended:
			if !errors.Is(*r.err, stream.ErrAgentRemoved) {
				t.Fatalf("pipeline ended with %v, want agent removed", *r.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("pipeline still running after its agent was removed")
		}

		_, sa2 := agent(t, "agent-002", ingesttest.AgentOptions{Total: 100})
		m := ingest.NewManager(context.Background(), ingest.ManagerOptions{Store: s.Ingest(), BatchInterval: 20 * time.Millisecond})
		m.Start("agent-002", ingest.HubSource{Hubs: hs, Agent: sa2})
		if got := m.Running(); !slices.Equal(got, []string{"agent-002"}) {
			t.Fatalf("running = %v", got)
		}
		m.Stop("agent-002")
		if got := m.Running(); len(got) != 0 {
			t.Fatalf("running after stop = %v", got)
		}
		m.Wait()
		// The hub's only subscriber left; it closes after its grace period.
		if !ingesttest.WaitFor(context.Background(), 20*time.Second, func() bool {
			for _, st := range hs.Stats() {
				if st.AgentID == "agent-002" && st.Subscribers > 0 {
					return false
				}
			}
			return true
		}) {
			t.Fatalf("hub still has subscribers: %+v", hs.Stats())
		}
	})
}

package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func testAlertState(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := must(s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"}))(t)
	r := must(s.AlertRules().Create(ctx, ruleInput("")))(t)
	as := s.AlertStates()
	w1 := time.Date(2026, 12, 4, 12, 5, 0, 0, time.UTC)
	w2 := w1.Add(time.Minute)
	ev := func(end time.Time) store.AlertEvent {
		return store.AlertEvent{RuleID: r.ID, RuleName: r.Name, AgentID: a.ID, Kind: store.TriggerThreshold,
			WindowStart: end.Add(-5 * time.Minute), WindowEnd: end, Complete: true, Payload: `{"error_rate":50}`}
	}
	st := store.AlertState{RuleID: r.ID, AgentID: a.ID, Status: store.AlertBreached, Since: w1, WindowEnd: w1, FiredWindowEnd: w1}
	ok(t, as.Commit(ctx, store.AlertCommit{State: st, EvaluatedAt: w1.Add(10 * time.Second), Triggered: true},
		func(tx store.AlertTx) error { _, err := tx.AddEvent(ctx, ev(w1)); return err }))
	// A second first commit, or one from a stale window, conflicts and
	// leaves no event behind.
	isErr(t, store.ErrConflict)(nil, as.Commit(ctx, store.AlertCommit{State: st, EvaluatedAt: w1},
		func(tx store.AlertTx) error { _, err := tx.AddEvent(ctx, ev(w2)); return err }))
	st2 := st
	st2.WindowEnd, st2.Status = w2, store.AlertOK
	st2.Since = time.Time{}
	isErr(t, store.ErrConflict)(nil, as.Commit(ctx, store.AlertCommit{State: st2, Prev: w2, EvaluatedAt: w2}, nil))
	ok(t, as.Commit(ctx, store.AlertCommit{State: st2, Prev: w1, EvaluatedAt: w2.Add(10 * time.Second)}, nil))
	l := must(as.List(ctx, r.ID))(t)
	if len(l) != 1 || l[0].Status != store.AlertOK || !l[0].WindowEnd.Equal(w2) || !l[0].FiredWindowEnd.Equal(w1) ||
		!l[0].Since.IsZero() || l[0].UpdatedAt.IsZero() {
		t.Fatalf("list = %+v", l)
	}
	evs := must(as.Events(ctx, r.ID))(t)
	if len(evs) != 1 || !evs[0].WindowEnd.Equal(w1) || !evs[0].Complete || evs[0].RuleName != r.Name {
		t.Fatalf("events = %+v", evs)
	}
	got := must(s.AlertRules().Get(ctx, r.ID))(t)
	if got.LastTriggeredAt == nil || !got.LastTriggeredAt.Equal(w1.Add(10*time.Second)) ||
		got.LastEvaluatedAt == nil || !got.LastEvaluatedAt.Equal(w2.Add(10*time.Second)) {
		t.Fatalf("rule times = %v %v", got.LastTriggeredAt, got.LastEvaluatedAt)
	}
	// The same window cannot raise two events.
	st3 := st2
	st3.WindowEnd = w2.Add(time.Minute)
	isErr(t, store.ErrConflict)(nil, as.Commit(ctx, store.AlertCommit{State: st3, Prev: w2, EvaluatedAt: w2},
		func(tx store.AlertTx) error { _, err := tx.AddEvent(ctx, ev(w1)); return err }))
	if l := must(as.List(ctx, r.ID))(t); !l[0].WindowEnd.Equal(w2) {
		t.Fatalf("a failed commit moved the state: %+v", l)
	}
	isErr(t, store.ErrInvalid)(nil, as.Commit(ctx, store.AlertCommit{State: store.AlertState{RuleID: r.ID, AgentID: a.ID,
		Status: "maybe", WindowEnd: w1}}, nil))
	missing := st
	missing.AgentID = "missing"
	isErr(t, store.ErrNotFound)(nil, as.Commit(ctx, store.AlertCommit{State: missing, EvaluatedAt: w1}, nil))
	// Deleting the rule drops its state and keeps its events.
	ok(t, s.AlertRules().Delete(ctx, r.ID))
	if l := must(as.List(ctx, r.ID))(t); len(l) != 0 {
		t.Fatalf("state after rule delete = %+v", l)
	}
	if evs := must(as.Events(ctx, r.ID))(t); len(evs) != 1 || evs[0].RuleID != "" {
		t.Fatalf("events after rule delete = %+v", evs)
	}
}

// testAlertStateConcurrent has many evaluators commit the same window: one
// wins, and exactly one event exists.
func testAlertStateConcurrent(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := must(s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"}))(t)
	r := must(s.AlertRules().Create(ctx, ruleInput("")))(t)
	w := time.Date(2026, 12, 4, 12, 5, 0, 0, time.UTC)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Go(func() {
			err := s.AlertStates().Commit(ctx, store.AlertCommit{
				State:       store.AlertState{RuleID: r.ID, AgentID: a.ID, Status: store.AlertBreached, Since: w, WindowEnd: w, FiredWindowEnd: w},
				EvaluatedAt: w, Triggered: true,
			}, func(tx store.AlertTx) error {
				_, err := tx.AddEvent(ctx, store.AlertEvent{RuleID: r.ID, RuleName: r.Name, AgentID: a.ID, Kind: store.TriggerThreshold,
					WindowStart: w.Add(-time.Minute), WindowEnd: w, Complete: true, Payload: `{}`})
				return err
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				won++
			case !errors.Is(err, store.ErrConflict):
				t.Errorf("commit: %v", err)
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d commits won, want 1", won)
	}
	if evs := must(s.AlertStates().Events(ctx, r.ID))(t); len(evs) != 1 {
		t.Fatalf("events = %d, want 1", len(evs))
	}
}

func testAlertRuns(t *testing.T, s store.Store) {
	ctx := context.Background()
	runs := s.AlertRuns()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	isErr(t, store.ErrNotFound)(runs.Next(ctx))
	r1 := must(runs.Queue(ctx, nil, now))(t)
	if r1.Status != store.RunQueued || len(r1.RuleIDs) != 0 || r1.RuleIDs == nil || r1.StartedAt != nil || r1.Triggered != nil {
		t.Fatalf("queued = %+v", r1)
	}
	// One run at a time (P6).
	isErr(t, store.ErrConflict)(runs.Queue(ctx, []string{"rule_x"}, now))
	ok(t, runs.Start(ctx, r1.ID, now.Add(time.Second)))
	isErr(t, store.ErrNotFound)(nil, runs.Start(ctx, r1.ID, now))
	isErr(t, store.ErrConflict)(runs.Queue(ctx, nil, now))
	isErr(t, store.ErrInvalid)(nil, runs.Finish(ctx, r1.ID, now, store.RunQueued, 0, ""))
	ok(t, runs.Finish(ctx, r1.ID, now.Add(2*time.Second), store.RunSucceeded, 3, ""))
	g := must(runs.Get(ctx, r1.ID))(t)
	if g.Status != store.RunSucceeded || g.Triggered == nil || *g.Triggered != 3 || g.StartedAt == nil || g.FinishedAt == nil ||
		!g.FinishedAt.Equal(now.Add(2*time.Second)) {
		t.Fatalf("finished = %+v", g)
	}
	r2 := must(runs.Queue(ctx, []string{"rule_a", "rule_b"}, now.Add(time.Minute)))(t)
	if n := must(runs.Next(ctx))(t); n.ID != r2.ID || len(n.RuleIDs) != 2 || n.RuleIDs[1] != "rule_b" {
		t.Fatalf("next = %+v", n)
	}
	ok(t, runs.Start(ctx, r2.ID, now.Add(time.Minute)))
	if n := must(runs.FailRunning(ctx, now.Add(2*time.Minute), "leader lost"))(t); n != 1 {
		t.Fatalf("failed %d runs, want 1", n)
	}
	if g := must(runs.Get(ctx, r2.ID))(t); g.Status != store.RunFailed || g.Error != "leader lost" {
		t.Fatalf("after fail = %+v", g)
	}
	must(runs.Queue(ctx, nil, now.Add(3*time.Minute)))(t)
	isErr(t, store.ErrNotFound)(runs.Get(ctx, "run_missing"))
}

func testSchedulerLease(t *testing.T, s store.Store) {
	ctx := context.Background()
	l := s.SchedulerLease()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ttl := 30 * time.Second
	if !must(l.Acquire(ctx, "alerts", "p1", now, ttl))(t) {
		t.Fatal("p1 did not get a free lease")
	}
	if must(l.Acquire(ctx, "alerts", "p2", now.Add(10*time.Second), ttl))(t) {
		t.Fatal("p2 took a held lease")
	}
	if !must(l.Acquire(ctx, "alerts", "p1", now.Add(20*time.Second), ttl))(t) {
		t.Fatal("p1 could not renew")
	}
	if must(l.Acquire(ctx, "alerts", "p2", now.Add(40*time.Second), ttl))(t) {
		t.Fatal("p2 took a renewed lease")
	}
	if !must(l.Acquire(ctx, "alerts", "p2", now.Add(50*time.Second), ttl))(t) {
		t.Fatal("p2 could not take an expired lease")
	}
	ok(t, l.Release(ctx, "alerts", "p1")) // not p1's any more: no effect
	if must(l.Acquire(ctx, "alerts", "p1", now.Add(55*time.Second), ttl))(t) {
		t.Fatal("a stale holder's release freed the lease")
	}
	ok(t, l.Release(ctx, "alerts", "p2"))
	if !must(l.Acquire(ctx, "alerts", "p1", now.Add(56*time.Second), ttl))(t) {
		t.Fatal("a released lease was not free")
	}
	if !must(l.Acquire(ctx, "other", "p2", now, ttl))(t) {
		t.Fatal("leases with other names interfere")
	}
	isErr(t, store.ErrInvalid)(l.Acquire(ctx, "alerts", "", now, ttl))
}

package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// settled is how long after a window ends the scheduler first evaluates
// it in these tests: the settle time and a second.
const settled = analytics.Settle + time.Second

// TestSchedulerClosedBrowser (#122): nobody has the dashboard open and no
// HTTP request arrives. A threshold rule on an agent whose error rate
// breaches raises exactly one event, from the server alone.
func TestSchedulerClosedBrowser(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(11, 59, 0))
		r := e.errorRule(5, 10)
		e.traffic(e.agent, at(11, 55, 0), at(12, 10, 0), 50, 200)
		e.traffic(e.agent, at(11, 55, 0), at(12, 10, 0), 50, 503)
		s := e.scheduler("p1")
		for m := 0; m < 6; m++ {
			e.step(s, at(12, m, 0).Add(settled))
		}
		evs := e.events(r.ID)
		if len(evs) != 1 || !evs[0].WindowEnd.Equal(at(12, 0, 0)) || evs[0].Kind != store.TriggerThreshold || !evs[0].Complete {
			t.Fatalf("events = %+v, want one for the window ending 12:00", evs)
		}
		var p Payload
		if err := json.Unmarshal([]byte(evs[0].Payload), &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Measures) != 1 || p.Measures[0].Value == nil || *p.Measures[0].Value != 50 || p.AgentID != e.agent {
			t.Fatalf("payload = %s", evs[0].Payload)
		}
		got, err := e.st.AlertRules().Get(context.Background(), r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.LastTriggeredAt == nil || got.LastEvaluatedAt == nil || !got.LastEvaluatedAt.After(*got.LastTriggeredAt) {
			t.Fatalf("rule times = %v %v", got.LastTriggeredAt, got.LastEvaluatedAt)
		}
		t.Logf("reproduce-first: closed browser, %d steps, %d event(s), first window end %s",
			6, len(evs), evs[0].WindowEnd.Format(time.RFC3339))
	})
}

// TestWindowBeyondTailAlert: 30,000 requests in five minutes (100 per
// second), with errors only in the first minute. The five-minute error
// rate from summaries matches the oracle computed from every request;
// v3's calculation, the last 5,000 lines only, sees no error at all and
// misses the breach.
func TestWindowBeyondTailAlert(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(5, 10)
		var all []int64 // every status, oldest first: the oracle's input
		for m := range 5 {
			minute := at(12, m, 0)
			for range 6000 {
				status := int64(200)
				if m == 0 {
					status = 500
				}
				e.sums.add(e.agent, minute, rec(status, 25))
				all = append(all, status)
			}
		}
		e.sums.cover(e.agent, at(12, 0, 0), at(12, 5, 0))
		errs := 0
		for _, s := range all {
			if s >= 400 {
				errs++
			}
		}
		oracle := float64(errs) / float64(len(all)) * 100
		tail, tailErrs := all[len(all)-5000:], 0
		for _, s := range tail {
			if s >= 400 {
				tailErrs++
			}
		}
		v3 := float64(tailErrs) / float64(len(tail)) * 100

		e.step(e.scheduler("p1"), at(12, 5, 0).Add(settled))
		evs := e.events(r.ID)
		if len(evs) != 1 {
			t.Fatalf("events = %d, want 1", len(evs))
		}
		var p Payload
		if err := json.Unmarshal([]byte(evs[0].Payload), &p); err != nil {
			t.Fatal(err)
		}
		got := *p.Measures[0].Value
		if got != oracle || oracle != 20 {
			t.Fatalf("summary error rate = %v, oracle %v", got, oracle)
		}
		if v3 > 10 {
			t.Fatalf("the v3 tail saw %v%%: the test does not reproduce the miss", v3)
		}
		t.Logf("reproduce-first: 30,000 requests, oracle error rate %.1f%%, summaries %.1f%% (breach, 1 event), v3 last-5,000-lines %.1f%% (no breach)",
			oracle, got, v3)
	})
}

// TestSustainedBreachFiresOnce: a breach that lasts 20 minutes raises one
// event.
func TestSustainedBreachFiresOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		e.traffic(e.agent, at(12, 0, 0), at(12, 20, 0), 10, 500)
		s := e.scheduler("p1")
		for m := 1; m <= 20; m++ {
			e.step(s, at(12, m, 0).Add(settled))
			e.step(s, at(12, m, 30)) // a second tick in the same minute changes nothing
		}
		if evs := e.events(r.ID); len(evs) != 1 || !evs[0].WindowEnd.Equal(at(12, 1, 0)) {
			t.Fatalf("events = %+v, want one at 12:01", evs)
		}
		if st := e.state(r.ID); st.Status != store.AlertBreached || !st.Since.Equal(at(12, 1, 0)) || !st.WindowEnd.Equal(at(12, 20, 0)) {
			t.Fatalf("state = %+v", st)
		}
	})
}

// TestResetAndRenewedBreach: breach, recovery, breach again raises two
// events; a window without data in between neither resets nor renews.
func TestResetAndRenewedBreach(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		e.traffic(e.agent, at(12, 0, 0), at(12, 3, 0), 10, 500)
		e.traffic(e.agent, at(12, 3, 0), at(12, 6, 0), 10, 200)
		e.traffic(e.agent, at(12, 6, 0), at(12, 8, 0), 10, 500)
		// 12:08 has no data, then the breach goes on.
		e.traffic(e.agent, at(12, 9, 0), at(12, 11, 0), 10, 500)
		s := e.scheduler("p1")
		want := map[int]string{3: store.AlertBreached, 4: store.AlertOK, 8: store.AlertBreached, 9: store.AlertUnknown, 10: store.AlertBreached}
		for m := 1; m <= 11; m++ {
			e.step(s, at(12, m, 0).Add(settled))
			if w, ok := want[m]; ok {
				if st := e.state(r.ID); st.Status != w {
					t.Fatalf("12:%02d state %s (%s), want %s", m, st.Status, st.Reason, w)
				}
			}
		}
		evs := e.events(r.ID)
		if len(evs) != 2 || !evs[0].WindowEnd.Equal(at(12, 1, 0)) || !evs[1].WindowEnd.Equal(at(12, 7, 0)) {
			t.Fatalf("events = %+v, want 12:01 and 12:07", evs)
		}
	})
}

// TestRestartMidWindow: the process stops in the middle of a breach and a
// new one starts with the same store. The breach is not raised again,
// and the evaluation resumes from the stored window.
func TestRestartMidWindow(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(5, 10)
		e.traffic(e.agent, at(11, 55, 0), at(12, 30, 0), 10, 500)
		first := e.scheduler("first")
		for m := 1; m <= 3; m++ {
			e.step(first, at(12, m, 0).Add(settled))
		}
		// The process exits cleanly and gives the lease up.
		if err := e.st.SchedulerLease().Release(context.Background(), LeaseName, "first"); err != nil {
			t.Fatal(err)
		}
		// A restarted process opens the store again.
		e.st = e.open(t)
		second := e.scheduler("second")
		e.step(second, at(12, 3, 40)) // the same window: nothing new
		for m := 4; m <= 6; m++ {
			e.step(second, at(12, m, 0).Add(settled))
		}
		if evs := e.events(r.ID); len(evs) != 1 {
			t.Fatalf("events = %+v, want one", evs)
		}
		if st := e.state(r.ID); !st.WindowEnd.Equal(at(12, 6, 0)) || st.Skipped != 0 {
			t.Fatalf("state = %+v", st)
		}
	})
}

// TestNoStartupHistoricalNotifications: the dashboard was down for two
// hours. On start no window from those hours is sent: the threshold rule
// that stayed breached raises nothing, the report rule sends only the
// window that just closed, and the gap is recorded as skipped (P5).
func TestNoStartupHistoricalNotifications(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(11, 59, 0))
		thr := e.errorRule(1, 10)
		report := e.rule(store.RuleInput{AgentID: e.agent, TriggerType: store.TriggerInterval, Interval: "15m",
			Parameters: []store.RuleParameter{{Parameter: "request_count", Enabled: true}}})
		e.traffic(e.agent, at(11, 50, 0), at(14, 30, 0), 10, 500)
		s := e.scheduler("p1")
		e.step(s, at(12, 0, 0).Add(settled))
		if len(e.events(thr.ID)) != 1 || len(e.events(report.ID)) != 1 {
			t.Fatalf("before the outage: %d and %d events", len(e.events(thr.ID)), len(e.events(report.ID)))
		}
		// Down from 12:00:20 to 14:00:11.
		e.st = e.open(t)
		s = e.scheduler("p2")
		e.clock.Set(at(14, 0, 0).Add(settled))
		if _, err := s.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
		if evs := e.events(thr.ID); len(evs) != 1 {
			t.Fatalf("threshold events after restart = %+v", evs)
		}
		evs := e.events(report.ID)
		if len(evs) != 2 || !evs[1].WindowEnd.Equal(at(14, 0, 0)) {
			t.Fatalf("report events after restart = %+v, want 12:00 and 14:00 only", evs)
		}
		for _, ev := range evs {
			if ev.WindowEnd.After(at(12, 0, 0)) && ev.WindowEnd.Before(at(14, 0, 0)) {
				t.Fatalf("a historical window was sent: %+v", ev)
			}
		}
		if st := e.state(report.ID); st.Skipped != 7 { // 12:15 … 13:45
			t.Fatalf("report skipped %d windows, want 7", st.Skipped)
		}
		if st := e.state(thr.ID); st.Skipped != 119 || st.Status != store.AlertBreached {
			t.Fatalf("threshold state = %+v, want 119 skipped and still breached", st)
		}
		// Started long after its window closed: recorded, not sent.
		e.clock.Set(at(14, 15, 0).Add(DefaultGrace + time.Minute))
		if _, err := e.scheduler("p2").Step(context.Background()); err != nil {
			t.Fatal(err)
		}
		if st := e.state(report.ID); st.Status != store.AlertSkipped || st.Reason != ReasonMissed || len(e.events(report.ID)) != 2 {
			t.Fatalf("late window: state %+v, %d events", st, len(e.events(report.ID)))
		}
	})
}

// TestIncompleteWindowHonest: a window with a minute of missing input is
// unknown, never ok or breached, and says why; it neither raises nor ends
// a breach.
func TestIncompleteWindowHonest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(5, 10)
		e.traffic(e.agent, at(12, 0, 0), at(12, 2, 0), 10, 500)
		// 12:02 is a gap: no record, no coverage.
		e.traffic(e.agent, at(12, 3, 0), at(12, 5, 0), 10, 500)
		s := e.scheduler("p1")
		e.step(s, at(12, 5, 0).Add(settled))
		st := e.state(r.ID)
		if st.Status != store.AlertUnknown || st.Reason != ReasonIncomplete || len(e.events(r.ID)) != 0 {
			t.Fatalf("state = %+v, events %d", st, len(e.events(r.ID)))
		}
		res, err := s.Measure(context.Background(), r, e.agent, at(12, 5, 0))
		if err != nil {
			t.Fatal(err)
		}
		if res.Measured.Complete || !res.Measured.HasData || res.Status != store.AlertUnknown {
			t.Fatalf("measure = %+v", res)
		}
		// No data at all for an agent that never sent anything.
		other := e.newAgent("edge-02")
		res, err = s.Measure(context.Background(), r, other, at(12, 5, 0))
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != store.AlertUnknown || res.Reason != ReasonNoData || res.Measured.Measures[0].Unavailable != NoData {
			t.Fatalf("no data = %+v", res)
		}
	})
}

// TestSingleSchedulerLease: two processes on one store step at the same
// moments; one leads at a time, and every window is raised once.
func TestSingleSchedulerLease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		report := e.rule(store.RuleInput{AgentID: e.agent, TriggerType: store.TriggerInterval, Interval: "5m",
			Parameters: []store.RuleParameter{{Parameter: "request_count", Enabled: true}}})
		e.traffic(e.agent, at(12, 0, 0), at(12, 30, 0), 10, 500)
		other := e.open(t) // the second process has its own connections
		a := e.scheduler("a")
		b := &Scheduler{Store: other, Summaries: e.sums, Holder: "b", Now: e.clock.Now}
		for m := 1; m <= 30; m++ {
			e.clock.Set(at(12, m, 0).Add(settled))
			var wg sync.WaitGroup
			var leads [2]bool
			for i, s := range []*Scheduler{a, b} {
				wg.Go(func() {
					lead, err := s.Step(context.Background())
					if err != nil {
						t.Error(err)
					}
					leads[i] = lead
				})
			}
			wg.Wait()
			if leads[0] == leads[1] {
				t.Fatalf("12:%02d leads = %v, want exactly one", m, leads)
			}
		}
		if n := len(e.events(r.ID)); n != 1 {
			t.Fatalf("threshold events = %d, want 1", n)
		}
		if n := len(e.events(report.ID)); n != 6 {
			t.Fatalf("report events = %d, want one per 5 minutes: 6", n)
		}
	})
}

// TestLeaseTakeoverAfterCrash: the leader dies without giving the lease
// up. Another process takes over once the lease expires, ends the run the
// dead leader left running, and evaluates from where it stopped.
func TestLeaseTakeoverAfterCrash(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		e.traffic(e.agent, at(12, 0, 0), at(12, 10, 0), 10, 500)
		a, b := e.scheduler("a"), e.scheduler("b")
		e.step(a, at(12, 1, 0).Add(settled))
		// a starts a run and dies.
		run, err := e.st.AlertRuns().Queue(ctx, nil, e.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.AlertRuns().Start(ctx, run.ID, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(at(12, 1, 0).Add(settled + DefaultLeaseTTL - time.Second))
		if lead, err := b.Step(ctx); err != nil || lead {
			t.Fatalf("b led %v (%v) before the lease expired", lead, err)
		}
		e.step(b, at(12, 2, 0).Add(settled+DefaultLeaseTTL))
		if got, _ := e.st.AlertRuns().Get(ctx, run.ID); got.Status != store.RunFailed {
			t.Fatalf("the dead leader's run is %s", got.Status)
		}
		if lead, _ := a.Step(ctx); lead {
			t.Fatal("the old leader took the lease back")
		}
		if evs := e.events(r.ID); len(evs) != 1 {
			t.Fatalf("events = %d, want 1", len(evs))
		}
		if st := e.state(r.ID); !st.WindowEnd.Equal(at(12, 2, 0)) {
			t.Fatalf("state = %+v", st)
		}
	})
}

// TestManualRunConcurrentWithScheduled: a manual run is queued while two
// processes step; it runs once, raises nothing the scheduled evaluation
// already raised, and a second run is refused while it waits (P6).
func TestManualRunConcurrentWithScheduled(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		e.traffic(e.agent, at(12, 0, 0), at(12, 5, 0), 10, 500)
		run, err := e.st.AlertRuns().Queue(ctx, []string{r.ID}, e.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.AlertRuns().Queue(ctx, nil, e.clock.Now()); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("second run = %v, want a conflict", err)
		}
		other := e.open(t)
		e.clock.Set(at(12, 1, 0).Add(settled))
		var wg sync.WaitGroup
		var procs []*Scheduler
		for i, st := range []store.Store{e.st, other} {
			s := &Scheduler{Store: st, Summaries: e.sums, Holder: fmt.Sprint("p", i), Now: e.clock.Now}
			procs = append(procs, s)
			wg.Go(func() {
				if _, err := s.Step(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		got, err := e.st.AlertRuns().Get(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != store.RunSucceeded || got.Triggered == nil || *got.Triggered != 1 {
			t.Fatalf("run = %+v, want succeeded with one event", got)
		}
		if n := len(e.events(r.ID)); n != 1 {
			t.Fatalf("events = %d, want 1", n)
		}
		// Queued again in the same minute: the window is done, nothing new.
		run2, err := e.st.AlertRuns().Queue(ctx, nil, e.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		e.clock.Set(at(12, 1, 30))
		for _, s := range procs {
			if _, err := s.Step(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := e.st.AlertRuns().Get(ctx, run2.ID); got.Status != store.RunSucceeded || *got.Triggered != 0 {
			t.Fatalf("second run = %+v", got)
		}
	})
}

// TestParserBaselinePersisted: v3 kept the parser counters of the last
// run in memory, so a restart measured from the agent's start. Summaries
// count each window by itself: a restarted scheduler measures exactly
// what the first one did.
func TestParserBaselinePersisted(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		th := 5.0
		r := e.rule(store.RuleInput{AgentID: e.agent, TriggerType: store.TriggerThreshold, SnapshotWindowMinutes: 5,
			Parameters: []store.RuleParameter{
				{Parameter: "parser_unknown_ratio", Enabled: true, Threshold: &th},
				{Parameter: "parser_error_ratio", Enabled: true},
			}})
		for m := range 5 {
			for i := range 100 {
				x := rec(200, 10)
				if i < 10 {
					x.Format = "mystery"
				}
				e.sums.add(e.agent, at(12, m, 0), x)
			}
		}
		e.sums.cover(e.agent, at(12, 0, 0), at(12, 5, 0))
		measure := func(s *Scheduler) []Measure {
			res, err := s.Measure(context.Background(), r, e.agent, at(12, 5, 0))
			if err != nil {
				t.Fatal(err)
			}
			return res.Measured.Measures
		}
		before := measure(e.scheduler("p1"))
		e.st = e.open(t)
		after := measure(e.scheduler("p2"))
		b, _ := json.Marshal(before)
		a, _ := json.Marshal(after)
		if string(a) != string(b) {
			t.Fatalf("after restart %s, before %s", a, b)
		}
		if v := *before[0].Value; v != 10 || !*before[0].Met {
			t.Fatalf("parser_unknown_ratio = %v, want 10 and met", v)
		}
		if v := *before[1].Value; v != 0 || before[1].Met != nil {
			t.Fatalf("parser_error_ratio = %+v", before[1])
		}
	})
}

// TestDailySummaryScheduleUTC: a daily summary at 09:00 UTC is sent once
// per day for the day before it, not before its time and not twice.
func TestDailySummaryScheduleUTC(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(8, 0, 0))
		r := e.rule(store.RuleInput{AgentID: e.agent, TriggerType: store.TriggerDailySummary, ScheduleTimeUTC: "09:00",
			Parameters: []store.RuleParameter{{Parameter: "top_status_codes", Enabled: true}}})
		e.traffic(e.agent, day.Add(-12*time.Hour), day.Add(36*time.Hour), 1, 200)
		s := e.scheduler("p1")
		e.step(s, at(8, 59, 50))
		if n := len(e.events(r.ID)); n != 0 {
			t.Fatalf("%d events before 09:00", n)
		}
		e.step(s, at(9, 0, 0).Add(settled))
		e.step(s, at(9, 5, 0))
		e.step(s, at(23, 59, 0))
		evs := e.events(r.ID)
		if len(evs) != 1 || !evs[0].WindowEnd.Equal(at(9, 0, 0)) || !evs[0].WindowStart.Equal(at(9, 0, 0).Add(-24*time.Hour)) ||
			evs[0].Kind != store.TriggerDailySummary {
			t.Fatalf("events = %+v", evs)
		}
		e.step(s, at(33, 0, 0).Add(settled)) // 09:00 the next day
		if evs := e.events(r.ID); len(evs) != 2 || !evs[1].WindowEnd.Equal(at(33, 0, 0)) {
			t.Fatalf("next day events = %+v", evs)
		}
	})
}

func TestLatestEnd(t *testing.T) {
	for _, c := range []struct {
		r    store.Rule
		now  time.Time
		want time.Time
	}{
		{store.Rule{TriggerType: store.TriggerThreshold}, at(12, 3, 9), at(12, 2, 0)},
		{store.Rule{TriggerType: store.TriggerThreshold}, at(12, 3, 10), at(12, 3, 0)},
		{store.Rule{TriggerType: store.TriggerInterval, Interval: "15m"}, at(12, 29, 0), at(12, 15, 0)},
		{store.Rule{TriggerType: store.TriggerInterval, Interval: "6h"}, at(13, 0, 0), at(12, 0, 0)},
		{store.Rule{TriggerType: store.TriggerDailySummary, ScheduleTimeUTC: "23:30"}, at(12, 0, 0), at(-1, 30, 0)},
		{store.Rule{TriggerType: store.TriggerDailySummary}, at(9, 0, 10), at(9, 0, 0)},
	} {
		if got := LatestEnd(c.r, c.now); !got.Equal(c.want) {
			t.Errorf("%s %s at %s: %s, want %s", c.r.TriggerType, c.r.Interval+c.r.ScheduleTimeUTC, c.now, got, c.want)
		}
	}
}

// TestLateCoverageRemeasured (T21.4): coverage for a closed minute often
// lands a few seconds after the first evaluation, with the next commit or
// heartbeat. The window reads as unknown at first and is measured again
// on the next tick, within the grace, so a real breach still fires, once.
// Before this, the window stayed unknown for good and the rehearsal's
// threshold rule never fired.
func TestLateCoverageRemeasured(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		for range 10 {
			e.sums.add(e.agent, at(12, 0, 0), rec(500, 40)) // not covered yet
		}
		s := e.scheduler("p1")
		e.step(s, at(12, 1, 0).Add(settled))
		if st := e.state(r.ID); st.Status != store.AlertUnknown || st.Reason != ReasonIncomplete || len(e.events(r.ID)) != 0 {
			t.Fatalf("first evaluation = %+v, %d events; want unknown, incomplete, none", st, len(e.events(r.ID)))
		}
		e.sums.cover(e.agent, at(12, 0, 0), at(12, 1, 0))
		e.step(s, at(12, 1, 0).Add(settled+20*time.Second))
		st := e.state(r.ID)
		if st.Status != store.AlertBreached || !st.WindowEnd.Equal(at(12, 1, 0)) || st.Skipped != 0 {
			t.Fatalf("second evaluation = %+v, want breached for the window ending 12:01", st)
		}
		e.step(s, at(12, 1, 0).Add(settled+40*time.Second))
		if evs := e.events(r.ID); len(evs) != 1 || !evs[0].WindowEnd.Equal(at(12, 1, 0)) || !evs[0].Complete {
			t.Fatalf("events = %+v, want one complete event for 12:01", evs)
		}
	})
}

// TestIncompleteWindowNotRemeasuredAfterGrace: past the grace an
// incomplete window is left as it is, and the next window goes on.
func TestIncompleteWindowNotRemeasuredAfterGrace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.clock.Set(at(12, 0, 0))
		r := e.errorRule(1, 10)
		e.sums.add(e.agent, at(12, 0, 0), rec(500, 40))
		s := e.scheduler("p1")
		s.Grace = 30 * time.Second
		e.step(s, at(12, 1, 0).Add(settled))
		e.sums.cover(e.agent, at(12, 0, 0), at(12, 1, 0))
		e.step(s, at(12, 1, 0).Add(settled+40*time.Second))
		if st := e.state(r.ID); st.Status != store.AlertUnknown || len(e.events(r.ID)) != 0 {
			t.Fatalf("after the grace = %+v, %d events; want it left unknown", st, len(e.events(r.ID)))
		}
	})
}

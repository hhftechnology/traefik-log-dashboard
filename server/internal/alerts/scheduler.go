package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// LeaseName is the scheduler's lease in store.SchedulerLease.
const LeaseName = "alerts"

// Defaults of a Scheduler.
const (
	// DefaultTick is how often a scheduler tries the lease and looks for
	// windows that closed. A window is evaluated within a tick of
	// settling.
	DefaultTick = 5 * time.Second
	// DefaultLeaseTTL is how long a lease outlives its last renewal, so
	// another process takes over within it after a crash.
	DefaultLeaseTTL = 30 * time.Second
	// DefaultGrace is how late a window may be evaluated. A window that
	// settled longer ago, because no scheduler was running, is recorded
	// as skipped and never sent (decision P5: skip, no catch-up), so a
	// restart never replays old windows as notifications.
	DefaultGrace = 5 * time.Minute
)

// Reasons recorded in rule state.
const (
	ReasonIncomplete = "incomplete_window"
	ReasonNoData     = "no_data"
	ReasonMissed     = "missed"
)

// Summaries answers summary queries; *analytics.Service is one.
type Summaries interface {
	Run(ctx context.Context, q analytics.Query) (analytics.Result, error)
}

// Scheduler evaluates alert rules from summaries. Every process may run
// one; only the holder of the lease evaluates, and the compare-and-set
// commit of each window keeps a breach to one event even if two ever
// overlap.
type Scheduler struct {
	Store      store.Store
	Summaries  Summaries
	Dispatcher Dispatcher // nil means delivery.Outbox
	// Holder names this process in the lease; empty picks a random one.
	Holder string
	// Now returns the current time; nil means time.Now.
	Now    func() time.Time
	Logger *slog.Logger
	// Tick, LeaseTTL and Grace default to the constants above.
	Tick, LeaseTTL, Grace time.Duration

	once   sync.Once
	mu     sync.Mutex // serializes Step
	leader bool
}

func (s *Scheduler) init() {
	s.once.Do(func() {
		if s.Holder == "" {
			s.Holder = store.NewID("sched_")
		}
		if s.Dispatcher == nil {
			s.Dispatcher = delivery.Outbox{}
		}
		if s.Logger == nil {
			s.Logger = slog.New(slog.DiscardHandler)
		}
		if s.Tick <= 0 {
			s.Tick = DefaultTick
		}
		if s.LeaseTTL <= 0 {
			s.LeaseTTL = DefaultLeaseTTL
		}
		if s.Grace <= 0 {
			s.Grace = DefaultGrace
		}
	})
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Run steps every Tick until ctx ends, then gives the lease up.
func (s *Scheduler) Run(ctx context.Context) {
	s.init()
	t := time.NewTicker(s.Tick)
	defer t.Stop()
	for {
		if _, err := s.Step(ctx); err != nil && ctx.Err() == nil {
			s.Logger.Warn("alert scheduler step failed", "error", err)
		}
		select {
		case <-ctx.Done():
			rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.Store.SchedulerLease().Release(rctx, LeaseName, s.Holder)
			cancel()
			return
		case <-t.C:
		}
	}
}

// Step takes or renews the lease and, holding it, runs the oldest queued
// manual run and then evaluates every enabled rule's latest closed
// window. It reports whether this process is the leader.
func (s *Scheduler) Step(ctx context.Context) (bool, error) {
	s.init()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	got, err := s.Store.SchedulerLease().Acquire(ctx, LeaseName, s.Holder, now, s.LeaseTTL)
	if err != nil || !got {
		s.leader = false
		return false, err
	}
	if !s.leader {
		// Runs left running belong to a leader that is gone.
		if n, err := s.Store.AlertRuns().FailRunning(ctx, now, "the scheduler running it stopped"); err != nil {
			return true, err
		} else if n > 0 {
			s.Logger.Warn("alert runs ended as failed after a scheduler change", "runs", n)
		}
		s.leader = true
	}
	var errs []error
	switch run, err := s.Store.AlertRuns().Next(ctx); {
	case err == nil:
		errs = append(errs, s.runManual(ctx, now, run))
	case !errors.Is(err, store.ErrNotFound):
		errs = append(errs, err)
	}
	_, err = s.Evaluate(ctx, now, nil)
	return true, errors.Join(append(errs, err)...)
}

func (s *Scheduler) runManual(ctx context.Context, now time.Time, run store.AlertRun) error {
	if err := s.Store.AlertRuns().Start(ctx, run.ID, now); err != nil {
		return err
	}
	n, err := s.Evaluate(ctx, now, run.RuleIDs)
	status, msg := store.RunSucceeded, ""
	if err != nil {
		status, msg = store.RunFailed, "evaluation failed"
		s.Logger.Warn("alert run failed", "run", run.ID, "error", err)
	}
	return errors.Join(err, s.Store.AlertRuns().Finish(ctx, run.ID, s.now(), status, n, msg))
}

// Evaluate evaluates the latest closed window of each enabled rule, or of
// the enabled rules among ruleIDs, on each of its agents, and returns the
// events raised. A window already evaluated is not evaluated again.
func (s *Scheduler) Evaluate(ctx context.Context, now time.Time, ruleIDs []string) (int64, error) {
	s.init()
	rules, err := s.Store.AlertRules().List(ctx)
	if err != nil {
		return 0, err
	}
	var all []store.Agent
	var fired int64
	var errs []error
	for _, r := range rules {
		if !r.Enabled || (len(ruleIDs) > 0 && !slices.Contains(ruleIDs, r.ID)) {
			continue
		}
		agents := []string{r.AgentID}
		if r.AgentID == "" {
			if all == nil {
				if all, err = s.Store.Agents().List(ctx); err != nil {
					return fired, err
				}
			}
			agents = agents[:0]
			for _, a := range all {
				agents = append(agents, a.ID)
			}
		}
		states, err := s.Store.AlertStates().List(ctx, r.ID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, agentID := range agents {
			var prev *store.AlertState
			if i := slices.IndexFunc(states, func(st store.AlertState) bool { return st.AgentID == agentID }); i >= 0 {
				prev = &states[i]
			}
			ok, err := s.evaluate(ctx, now, r, agentID, prev)
			switch {
			case err == nil:
				if ok {
					fired++
				}
			case errors.Is(err, store.ErrConflict):
				// Another evaluator committed this window first.
			case errors.Is(err, store.ErrNotFound):
				// The rule or agent went away while it was evaluated.
			default:
				errs = append(errs, fmt.Errorf("rule %s agent %s: %w", r.ID, agentID, err))
			}
		}
	}
	return fired, errors.Join(errs...)
}

// Period is how often a rule's windows end: every minute for a threshold
// rule, its interval for an interval rule, and a day for a daily summary.
func Period(r store.Rule) time.Duration {
	switch r.TriggerType {
	case store.TriggerInterval:
		if d, ok := Intervals[r.Interval]; ok {
			return d
		}
		return 5 * time.Minute
	case store.TriggerDailySummary:
		return 24 * time.Hour
	}
	return time.Minute
}

// Window is a rule's window length.
func Window(r store.Rule) time.Duration {
	m := r.SnapshotWindowMinutes
	if m <= 0 {
		m = 5
	}
	return time.Duration(min(m, MaxWindowMinutes)) * time.Minute
}

// LatestEnd is the end of the rule's latest window that has closed and
// settled at now. Interval windows end on multiples of the interval from
// midnight UTC; a daily summary's window ends at its schedule time.
func LatestEnd(r store.Rule, now time.Time) time.Time {
	ready := now.Add(-analytics.Settle)
	if r.TriggerType != store.TriggerDailySummary {
		return analytics.Floor(ready, Period(r))
	}
	at := r.ScheduleTimeUTC
	if at == "" {
		at = DefaultScheduleTime
	}
	h, _ := strconv.Atoi(at[:2])
	m, _ := strconv.Atoi(at[3:])
	end := analytics.Floor(ready, 24*time.Hour).Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
	if end.After(ready) {
		end = end.Add(-24 * time.Hour)
	}
	return end
}

// Payload is what an event carries: the rule, the window and what was
// measured.
type Payload struct {
	RuleID      string    `json:"ruleId"`
	RuleName    string    `json:"ruleName"`
	TriggerType string    `json:"triggerType"`
	AgentID     string    `json:"agentId"`
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
	Complete    bool      `json:"complete"`
	HasData     bool      `json:"hasData"`
	Measures    []Measure `json:"measures"`
}

// AgentResult is one agent's latest window, measured and judged.
type AgentResult struct {
	AgentID  string
	Measured Measured
	// Status is what the window says: ok, breached or unknown for a
	// threshold rule, reported for the others.
	Status string
	Reason string
}

// Measure measures the rule's window that ends at end on one agent and
// judges it, without storing anything.
func (s *Scheduler) Measure(ctx context.Context, r store.Rule, agentID string, end time.Time) (AgentResult, error) {
	w := Window(r)
	res, err := s.Summaries.Run(ctx, analytics.Query{AgentIDs: []string{agentID}, From: end.Add(-w), To: end, Bucket: time.Minute})
	if err != nil {
		return AgentResult{}, err
	}
	m := Measured{WindowStart: end.Add(-w), WindowEnd: end, HasData: res.Total != nil,
		Complete: res.Total != nil && res.Complete, Measures: MeasureRule(r, res.Total, w)}
	out := AgentResult{AgentID: agentID, Measured: m}
	switch {
	case r.TriggerType != store.TriggerThreshold:
		out.Status = store.AlertReported
		if !m.HasData {
			out.Reason = ReasonNoData
		} else if !m.Complete {
			out.Reason = ReasonIncomplete
		}
	case !m.HasData:
		out.Status, out.Reason = store.AlertUnknown, ReasonNoData
	case !m.Complete:
		// An incomplete window is never read as healthy or breached.
		out.Status, out.Reason = store.AlertUnknown, ReasonIncomplete
	case Breached(r, m.Measures):
		out.Status = store.AlertBreached
	default:
		out.Status = store.AlertOK
	}
	return out, nil
}

// remeasure reports whether a threshold rule's window ending at end, which
// prev already holds, is still unknown for want of coverage and within the
// grace, so it is measured again rather than left unknown for good.
func (s *Scheduler) remeasure(r store.Rule, prev *store.AlertState, end, now time.Time) bool {
	return r.TriggerType == store.TriggerThreshold && end.Equal(prev.WindowEnd) &&
		prev.Status == store.AlertUnknown && prev.Reason == ReasonIncomplete &&
		now.Sub(end.Add(analytics.Settle)) <= s.Grace
}

// evaluate decides one rule on one agent for its latest closed window and
// commits the outcome. It reports whether an event was raised.
func (s *Scheduler) evaluate(ctx context.Context, now time.Time, r store.Rule, agentID string, prev *store.AlertState) (bool, error) {
	end := LatestEnd(r, now)
	next := store.AlertState{RuleID: r.ID, AgentID: agentID, WindowEnd: end}
	var prevEnd time.Time
	again := false
	if prev != nil {
		prevEnd = prev.WindowEnd
		next.Since, next.FiredWindowEnd, next.Skipped = prev.Since, prev.FiredWindowEnd, prev.Skipped
		if !end.After(prevEnd) {
			// A window that was incomplete when it closed is measured
			// again on later ticks, within the grace, since its coverage
			// arrives with the next commit or heartbeat (T21.4). Any
			// other window that was already evaluated is done.
			if !s.remeasure(r, prev, end, now) {
				return false, nil
			}
			again = true
		} else {
			// Windows between the last one and this one were never seen.
			next.Skipped += max(int64(end.Sub(prevEnd)/Period(r))-1, 0)
		}
	} else if !end.After(r.CreatedAt) {
		return false, nil // a new rule starts with its first window after it was made
	}
	commit := store.AlertCommit{State: next, Prev: prevEnd, EvaluatedAt: now}
	if !again && now.Sub(end.Add(analytics.Settle)) > s.Grace {
		commit.State.Status, commit.State.Reason = store.AlertSkipped, ReasonMissed
		commit.State.Skipped++
		s.Logger.Info("alert window skipped", "rule", r.ID, "agent", agentID, "window_end", end,
			"skipped_total", commit.State.Skipped)
		return false, s.Store.AlertStates().Commit(ctx, commit, nil)
	}
	res, err := s.Measure(ctx, r, agentID, end)
	if err != nil {
		return false, err
	}
	commit.State.Status, commit.State.Reason = res.Status, res.Reason
	fire := false
	switch res.Status {
	case store.AlertBreached:
		// Fire on the transition into breach; an unknown window in the
		// middle neither ends nor restarts it.
		if next.Since.IsZero() {
			commit.State.Since, fire = end, true
		}
	case store.AlertOK:
		commit.State.Since = time.Time{} // re-armed
	case store.AlertReported:
		fire = true
	}
	if !fire {
		return false, s.Store.AlertStates().Commit(ctx, commit, nil)
	}
	commit.State.FiredWindowEnd, commit.Triggered = end, true
	body, err := json.Marshal(Payload{RuleID: r.ID, RuleName: r.Name, TriggerType: r.TriggerType, AgentID: agentID,
		WindowStart: res.Measured.WindowStart, WindowEnd: end, Complete: res.Measured.Complete,
		HasData: res.Measured.HasData, Measures: res.Measured.Measures})
	if err != nil {
		return false, err
	}
	ev := store.AlertEvent{RuleID: r.ID, RuleName: r.Name, AgentID: agentID, Kind: r.TriggerType,
		WindowStart: res.Measured.WindowStart, WindowEnd: end, Complete: res.Measured.Complete, Payload: string(body)}
	err = s.Store.AlertStates().Commit(ctx, commit, func(tx store.AlertTx) error {
		return s.Dispatcher.Enqueue(ctx, tx, ev)
	})
	return err == nil, err
}

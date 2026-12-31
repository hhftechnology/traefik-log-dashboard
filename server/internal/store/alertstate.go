package store

import (
	"context"
	"time"
)

// Alert rule state statuses, per rule and agent, for the latest window the
// scheduler evaluated.
const (
	// AlertOK is a complete window with no breach.
	AlertOK = "ok"
	// AlertBreached is a complete window over a threshold.
	AlertBreached = "breached"
	// AlertUnknown is a window the summaries cannot decide: incomplete,
	// or with no data. It is never read as healthy or breached.
	AlertUnknown = "unknown"
	// AlertSkipped is a window missed while the scheduler was not
	// running, recorded instead of evaluated (decision P5).
	AlertSkipped = "skipped"
	// AlertReported is a report window (interval or daily summary) that
	// raised its report.
	AlertReported = "reported"
)

// AlertState is what the scheduler knows about one rule on one agent.
// Times are window ends; a zero time means never.
type AlertState struct {
	RuleID  string
	AgentID string
	Status  string
	// Since is the end of the first window of the current breach, for a
	// breached threshold rule; zero otherwise.
	Since time.Time
	// WindowEnd is the end of the last window evaluated or skipped.
	WindowEnd time.Time
	// FiredWindowEnd is the end of the last window that raised an event.
	FiredWindowEnd time.Time
	// Reason says why the status is unknown or skipped, such as
	// "incomplete_window", "no_data" or "missed".
	Reason string
	// Skipped counts every window skipped so far.
	Skipped   int64
	UpdatedAt time.Time
}

// AlertEvent is one alert the scheduler raised: a threshold rule that
// became breached, or a report window that came due. The delivery outbox
// (T13.2) reads them. One rule, agent and window raise at most one event.
type AlertEvent struct {
	ID          string
	RuleID      string // empty after the rule is deleted
	RuleName    string
	AgentID     string
	Kind        string // the rule's trigger type
	WindowStart time.Time
	WindowEnd   time.Time
	// Complete is false when the window had missing input; a report is
	// still raised and says so.
	Complete bool
	// Payload is the measured values as JSON.
	Payload   string
	CreatedAt time.Time
}

// AlertTx is the transaction an evaluation commits in. A dispatcher adds
// its events through it, so an event exists exactly when the state that
// raised it does.
type AlertTx interface {
	// AddEvent stores an event. ErrConflict means the rule, agent and
	// window already raised one.
	AddEvent(ctx context.Context, e AlertEvent) (AlertEvent, error)
	// EnqueueDeliveries adds one pending outbox item for each enabled
	// destination of e's rule, due at once, and returns how many it
	// added. An item that already exists for the rule, agent, window and
	// destination is left as it is, so enqueueing twice adds nothing.
	EnqueueDeliveries(ctx context.Context, e AlertEvent) (int, error)
}

// AlertCommit is the outcome of one window for one rule and agent.
type AlertCommit struct {
	// State is the new state; State.WindowEnd is the window evaluated.
	State AlertState
	// Prev is the WindowEnd the evaluator read; zero when there was no
	// state yet. The commit fails with ErrConflict when the stored state
	// moved since, so two evaluators never both commit one window.
	Prev time.Time
	// EvaluatedAt is written to the rule's last evaluation time.
	EvaluatedAt time.Time
	// Triggered also writes it to the rule's last trigger time.
	Triggered bool
}

// AlertStates stores rule state and the events evaluations raise.
type AlertStates interface {
	// List returns the state of one rule on each agent, by agent ID.
	List(ctx context.Context, ruleID string) ([]AlertState, error)
	// Commit writes c and calls fn, when not nil, in the same
	// transaction: both happen or neither does. It returns ErrConflict
	// when the state moved past c.Prev, and ErrNotFound when the rule or
	// agent is gone.
	Commit(ctx context.Context, c AlertCommit, fn func(AlertTx) error) error
	// Events returns a rule's events, oldest window first, then by agent.
	Events(ctx context.Context, ruleID string) ([]AlertEvent, error)
}

// Alert run statuses.
const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
)

// AlertRun is a manual alert run.
type AlertRun struct {
	ID string
	// RuleIDs are the rules to evaluate; empty means every enabled rule.
	RuleIDs    []string
	Status     string
	QueuedAt   time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
	// Triggered is the events the run raised; nil until it ends.
	Triggered *int64
	Error     string
}

// AlertRuns stores manual runs. At most one is queued or running at a
// time (decision P6).
type AlertRuns interface {
	// Queue stores a queued run. ErrConflict means one is already queued
	// or running.
	Queue(ctx context.Context, ruleIDs []string, now time.Time) (AlertRun, error)
	Get(ctx context.Context, id string) (AlertRun, error)
	// Next returns the oldest queued run, or ErrNotFound.
	Next(ctx context.Context) (AlertRun, error)
	// Start marks a queued run running. ErrNotFound when it is not queued.
	Start(ctx context.Context, id string, now time.Time) error
	// Finish ends a running run with status RunSucceeded or RunFailed.
	Finish(ctx context.Context, id string, now time.Time, status string, triggered int64, errMsg string) error
	// FailRunning ends every running run as failed: a new scheduler
	// leader calls it, since the leader that ran them is gone.
	FailRunning(ctx context.Context, now time.Time, errMsg string) (int64, error)
}

// SchedulerLease elects one scheduler among processes sharing a store.
type SchedulerLease interface {
	// Acquire takes or renews the named lease for holder until now+ttl.
	// It reports false while another holder's lease has not expired.
	Acquire(ctx context.Context, name, holder string, now time.Time, ttl time.Duration) (bool, error)
	// Release gives the lease up if holder has it.
	Release(ctx context.Context, name, holder string) error
}

// ValidateAlertState checks a state before it is stored.
func ValidateAlertState(s AlertState) error {
	switch {
	case s.RuleID == "" || s.AgentID == "":
		return invalid("alert state needs a rule and an agent")
	case s.WindowEnd.IsZero():
		return invalid("alert state needs a window end")
	}
	switch s.Status {
	case AlertOK, AlertBreached, AlertUnknown, AlertSkipped, AlertReported:
		return nil
	}
	return invalid("alert state status %q", s.Status)
}

// ValidateAlertEvent checks an event before it is stored.
func ValidateAlertEvent(e AlertEvent) error {
	switch {
	case e.RuleID == "" || e.AgentID == "":
		return invalid("alert event needs a rule and an agent")
	case !e.WindowEnd.After(e.WindowStart):
		return invalid("alert event window is empty")
	}
	switch e.Kind {
	case TriggerInterval, TriggerThreshold, TriggerDailySummary:
		return nil
	}
	return invalid("alert event kind %q", e.Kind)
}

// ValidateRunEnd checks the status a run ends with.
func ValidateRunEnd(status string) error {
	if status != RunSucceeded && status != RunFailed {
		return invalid("run end status %q", status)
	}
	return nil
}

// MillisOrZero is t in Unix milliseconds, 0 for the zero time.
func MillisOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// TimeOrZero is the inverse of MillisOrZero, in UTC.
func TimeOrZero(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

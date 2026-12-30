package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Health statuses, as the contract's Agent.status and AgentHealth.status
// name them.
const (
	StatusOnline       = "online"
	StatusOffline      = "offline"
	StatusUnauthorized = "unauthorized"
	StatusUnknown      = "unknown"
)

// Error codes of a failed check. The contract's error code set is open;
// these are its agent codes.
const (
	CodeUnresolvable = "agent_unresolvable" // the host name does not resolve (#230)
	CodeUnreachable  = "agent_unreachable"  // no answer, refused, or a bad answer
	CodeUnauthorized = "agent_unauthorized" // the agent refused the token
	CodeTimeout      = "agent_timeout"      // no answer within the check timeout
	CodeIncompatible = "agent_incompatible" // the agent has no v4 health route
)

// Result is one health check's outcome. Message never holds a token or a
// URL's credentials; it may name the agent's host.
type Result struct {
	AgentID   string
	Status    string
	CheckedAt time.Time // zero before the first check
	// Latency is the round trip of a check that got an answer; LatencyOK
	// is false when it did not complete.
	Latency   time.Duration
	LatencyOK bool
	Version   string // from its status route; empty when it reports none
	// APIVersion is the agent API version its status route reports;
	// empty when it reports none.
	APIVersion string
	Code       string // empty when the check passed
	Message    string // empty when the check passed
}

// Target is what a probe needs. Token is a credential: never log it.
type Target struct {
	ID    string
	URL   string
	Token string
	// Disabled agents are not checked in the background until a user
	// enables them again; a check-now request still probes them.
	Disabled bool
}

// parked is how far ahead a disabled agent's next check is put: in
// effect never, until Refresh sees it enabled.
const parked = 100 * 365 * 24 * time.Hour

// nextFor is when an agent whose target changed at now falls due.
func nextFor(t Target, now time.Time) time.Time {
	if t.Disabled {
		return now.Add(parked)
	}
	return now
}

// Prober checks one agent. It must return within ctx and never retry.
type Prober interface {
	Probe(ctx context.Context, t Target) Result
}

// Checker defaults.
const (
	DefaultConcurrency    = 8
	DefaultCheckTimeout   = 5 * time.Second
	DefaultCheckInterval  = 30 * time.Second
	DefaultMaxBackoff     = 5 * time.Minute
	DefaultManualInterval = 10 * time.Second
	// lastSeenRefresh bounds how often an agent that stays online has its
	// last-seen time written to the store.
	lastSeenRefresh = 5 * time.Minute
)

// CheckerOptions configure a Checker. Zero values take the defaults.
type CheckerOptions struct {
	Agents store.Agents
	Prober Prober // nil: an HTTPProber with Timeout
	// Concurrency bounds the checks in flight at once, manual ones
	// included.
	Concurrency int
	// Timeout bounds one check, connection included.
	Timeout time.Duration
	// Interval is the time between checks of a healthy agent. Each wait
	// is jittered by up to a fifth either way, so checks spread out.
	Interval time.Duration
	// MaxBackoff caps the wait after repeated failures; the wait doubles
	// from Interval with each failure.
	MaxBackoff time.Duration
	// ManualInterval is the least time between two check-now requests for
	// one agent.
	ManualInterval time.Duration
	Logger         *slog.Logger
	// Now and Jitter are for tests: Jitter returns the wait to use for d.
	Now    func() time.Time
	Jitter func(d time.Duration) time.Duration
}

// RateLimitedError is a check-now request inside ManualInterval.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("agent health was checked moments ago; try again in %s", e.RetryAfter.Round(time.Second))
}

// Checker checks every registered agent in the background, with bounded
// concurrency, a jittered interval and exponential backoff for agents that
// fail, so a fleet of unreachable agents never makes a storm of requests.
// It keeps each agent's last result and writes status and last-seen time
// to the store. Liveness and readiness never depend on its results.
type Checker struct {
	o    CheckerOptions
	sem  chan struct{}
	wake chan struct{}

	mu     sync.Mutex
	listed bool
	agents map[string]*agentState
}

type agentState struct {
	target   Target
	res      Result
	next     time.Time
	failures int
	manualAt time.Time
	running  bool
	// stored is the status last written to the store, and storedAt when.
	stored   string
	storedAt time.Time
}

// NewChecker returns a checker with no agents; Refresh or Run loads them.
func NewChecker(o CheckerOptions) *Checker {
	if o.Concurrency <= 0 {
		o.Concurrency = DefaultConcurrency
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultCheckTimeout
	}
	if o.Interval <= 0 {
		o.Interval = DefaultCheckInterval
	}
	if o.MaxBackoff < o.Interval {
		o.MaxBackoff = max(DefaultMaxBackoff, o.Interval)
	}
	if o.ManualInterval <= 0 {
		o.ManualInterval = DefaultManualInterval
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Jitter == nil {
		o.Jitter = jitter
	}
	if o.Prober == nil {
		o.Prober = NewHTTPProber(o.Timeout)
	}
	return &Checker{
		o:      o,
		sem:    make(chan struct{}, o.Concurrency),
		wake:   make(chan struct{}, 1),
		agents: map[string]*agentState{},
	}
}

// jitter spreads d by up to a fifth either way.
func jitter(d time.Duration) time.Duration {
	return d - d/5 + time.Duration(rand.Int64N(int64(2*d/5)+1))
}

// Notify tells the checker the registry changed. It re-reads the
// registry at once and checks new or changed agents straight away.
func (c *Checker) Notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Refresh re-reads the registry: new agents are due at once, agents whose
// URL, token or enabled state changed are due at once with their backoff
// cleared, disabled agents are not due, and removed agents are dropped
// with their results.
func (c *Checker) Refresh(ctx context.Context) error {
	list, err := c.o.Agents.List(ctx)
	if err != nil {
		return fmt.Errorf("list agents: %w", err)
	}
	targets := make([]Target, 0, len(list))
	stored := make(map[string]string, len(list))
	for _, a := range list {
		token := ""
		if a.HasToken {
			if token, err = c.o.Agents.Credential(ctx, a.ID); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					continue // removed meanwhile
				}
				return fmt.Errorf("agent %s credential: %w", a.ID, err)
			}
		}
		targets = append(targets, Target{ID: a.ID, URL: a.URL, Token: token, Disabled: !a.Enabled})
		stored[a.ID] = a.Status
	}
	now := c.o.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := make(map[string]bool, len(targets))
	for _, t := range targets {
		keep[t.ID] = true
		s, ok := c.agents[t.ID]
		if !ok {
			c.agents[t.ID] = &agentState{
				target: t, next: nextFor(t, now), stored: stored[t.ID],
				res: Result{AgentID: t.ID, Status: StatusUnknown},
			}
			continue
		}
		if s.target != t {
			s.target, s.next, s.failures = t, nextFor(t, now), 0
		}
	}
	for id := range c.agents {
		if !keep[id] {
			delete(c.agents, id)
		}
	}
	c.listed = true
	return nil
}

// Run refreshes the registry and checks agents as they fall due until ctx
// ends. A registry that can't be read is retried after Interval.
func (c *Checker) Run(ctx context.Context) {
	refresh := true
	for {
		if refresh {
			if err := c.Refresh(ctx); err != nil && ctx.Err() == nil {
				c.o.Logger.Warn("agent health: registry not read", "err", err)
			}
		}
		c.RunDue(ctx)
		wait := c.o.Interval
		if next, ok := c.nextDue(); ok {
			wait = max(next.Sub(c.o.Now()), 0)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-c.wake:
			timer.Stop()
			refresh = true
		case <-timer.C:
			refresh = false
		}
	}
}

// nextDue returns the earliest time an agent falls due.
func (c *Checker) nextDue() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var next time.Time
	found := false
	for _, s := range c.agents {
		if !s.running && (!found || s.next.Before(next)) {
			next, found = s.next, true
		}
	}
	return next, found
}

// RunDue checks every agent that is due, at most Concurrency at once, and
// returns when they are done.
func (c *Checker) RunDue(ctx context.Context) {
	now := c.o.Now()
	c.mu.Lock()
	var due []*agentState
	for _, s := range c.agents {
		if !s.running && !s.next.After(now) {
			s.running = true
			due = append(due, s)
		}
	}
	c.mu.Unlock()
	var wg sync.WaitGroup
	for len(due) > 0 {
		s := due[0]
		select {
		case c.sem <- struct{}{}:
		case <-ctx.Done():
			c.release(due)
			wg.Wait()
			return
		}
		due = due[1:]
		wg.Go(func() {
			defer func() { <-c.sem }()
			c.check(ctx, s)
		})
	}
	wg.Wait()
}

// release marks unstarted checks as not running.
func (c *Checker) release(due []*agentState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range due {
		s.running = false
	}
}

// check probes one agent, records the result and schedules the next
// check. s.running is set by the caller and cleared here.
func (c *Checker) check(ctx context.Context, s *agentState) Result {
	c.mu.Lock()
	t := s.target
	c.mu.Unlock()
	pctx, cancel := context.WithTimeout(ctx, c.o.Timeout)
	res := c.o.Prober.Probe(pctx, t)
	cancel()
	now := c.o.Now()
	res.AgentID, res.CheckedAt = t.ID, now
	if res.Status == "" {
		res.Status = StatusOffline
	}

	c.mu.Lock()
	s.running = false
	if ctx.Err() != nil && res.Status != StatusOnline {
		// Shutdown cut the check short; it says nothing about the agent.
		c.mu.Unlock()
		return res
	}
	s.res = res
	if res.Status == StatusOnline {
		s.failures = 0
		s.next = now.Add(c.o.Jitter(c.o.Interval))
	} else {
		s.failures++
		s.next = now.Add(c.o.Jitter(c.backoff(s.failures)))
	}
	if s.target.Disabled {
		s.next = now.Add(parked)
	}
	write := res.Status != s.stored || (res.Status == StatusOnline && now.Sub(s.storedAt) >= lastSeenRefresh)
	if write {
		s.stored, s.storedAt = res.Status, now
	}
	c.mu.Unlock()

	if write {
		c.store(ctx, t.ID, res)
	}
	return res
}

// backoff is the wait after n failures in a row: Interval doubled n-1
// times, capped at MaxBackoff.
func (c *Checker) backoff(n int) time.Duration {
	d := c.o.Interval
	for i := 1; i < n && d < c.o.MaxBackoff; i++ {
		d *= 2
	}
	return min(d, c.o.MaxBackoff)
}

// store writes status, and last-seen time for an agent that answered. An
// agent removed meanwhile is not an error.
func (c *Checker) store(ctx context.Context, id string, res Result) {
	p := store.AgentPatch{Status: &res.Status}
	if res.Status == StatusOnline {
		seen := res.CheckedAt.UTC()
		p.LastSeen = &seen
	}
	if _, err := c.o.Agents.Update(ctx, id, p); err != nil && !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
		c.o.Logger.Warn("agent health: status not stored", "agent_id", id, "err", err)
	}
	if res.Status != StatusOnline {
		c.o.Logger.Info("agent health check failed", "agent_id", id, "code", res.Code, "message", res.Message)
	}
}

// Get returns an agent's last result; Status is unknown before its first
// check. ok is false for an agent the checker does not know.
func (c *Checker) Get(id string) (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.agents[id]
	if !ok {
		return Result{}, false
	}
	return s.res, true
}

// ErrUnknownAgent is a request for an agent not registered.
var ErrUnknownAgent = errors.New("agent not registered")

// Health returns an agent's last result, re-reading the registry once
// when the agent is not known yet, so an agent registered a moment ago is
// found before the background loop sees it.
func (c *Checker) Health(ctx context.Context, id string) (Result, error) {
	if res, ok := c.Get(id); ok {
		return res, nil
	}
	if err := c.Refresh(ctx); err != nil {
		return Result{}, err
	}
	if res, ok := c.Get(id); ok {
		return res, nil
	}
	return Result{}, ErrUnknownAgent
}

// CheckNow checks one agent at once and returns the result. It answers
// RateLimitedError when the agent was checked by request less than
// ManualInterval ago, and ErrUnknownAgent for an agent not registered.
func (c *Checker) CheckNow(ctx context.Context, id string) (Result, error) {
	c.mu.Lock()
	_, known := c.agents[id]
	c.mu.Unlock()
	if !known {
		// The registry may have changed without a Notify.
		if err := c.Refresh(ctx); err != nil {
			return Result{}, err
		}
	}
	now := c.o.Now()
	c.mu.Lock()
	s, ok := c.agents[id]
	if !ok {
		c.mu.Unlock()
		return Result{}, ErrUnknownAgent
	}
	if wait := c.o.ManualInterval - now.Sub(s.manualAt); !s.manualAt.IsZero() && wait > 0 {
		c.mu.Unlock()
		return Result{}, &RateLimitedError{RetryAfter: wait}
	}
	s.manualAt = now
	if s.running {
		// A background check is in flight; its result is as fresh.
		c.mu.Unlock()
		return c.waitRunning(ctx, id)
	}
	s.running = true
	c.mu.Unlock()

	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		c.release([]*agentState{s})
		return Result{}, ctx.Err()
	}
	defer func() { <-c.sem }()
	return c.check(ctx, s), nil
}

// waitRunning waits for an in-flight check of id and returns its result.
func (c *Checker) waitRunning(ctx context.Context, id string) (Result, error) {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		c.mu.Lock()
		s, ok := c.agents[id]
		if !ok {
			c.mu.Unlock()
			return Result{}, ErrUnknownAgent
		}
		if !s.running {
			res := s.res
			c.mu.Unlock()
			return res, nil
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-tick.C:
		}
	}
}

// Counts is the agents block of the readiness report.
type Counts struct {
	Configured int
	// Checked is false until the registry was read and every agent was
	// checked at least once; Reachable and Unreachable are then unknown.
	Checked     bool
	Reachable   int
	Unreachable int
}

// Summary counts agents by their last result. With no agents configured
// the counts are known and zero.
func (c *Checker) Summary() Counts {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := Counts{Configured: len(c.agents), Checked: c.listed}
	for _, s := range c.agents {
		switch {
		case s.res.CheckedAt.IsZero():
			n.Checked = false
		case s.res.Status == StatusOnline:
			n.Reachable++
		default:
			n.Unreachable++
		}
	}
	return n
}

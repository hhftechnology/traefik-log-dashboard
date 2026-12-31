package alerts

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const installID = "0123456789abcdef0123456789abcdef"

// day is the synthetic date every test runs on.
var day = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

func at(h, m, s int) time.Time {
	return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
}

// each runs fn on SQLite and on PostgreSQL, each with a new store whose
// clock the test sets.
func each(t *testing.T, fn func(t *testing.T, e *env)) {
	for _, name := range []string{"sqlite", "postgres"} {
		t.Run(name, func(t *testing.T) {
			clock := &storetest.Clock{}
			clock.Set(at(0, 0, 0))
			open := opener(t, name, clock)
			e := &env{t: t, clock: clock, open: open, sums: newFakeSummaries()}
			e.st = open(t)
			e.agent = e.newAgent("edge-01")
			dst, err := e.st.Destinations().Create(context.Background(), store.DestinationInput{
				Name: "synthetic", Type: store.DestinationWebhook, URL: "https://hooks.example.test/synthetic", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			e.dest = dst.ID
			fn(t, e)
		})
	}
}

func opener(t *testing.T, engine string, clock *storetest.Clock) func(*testing.T) store.Store {
	dir := t.TempDir()
	if engine == "sqlite" {
		return func(t *testing.T) store.Store {
			s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID, Now: clock.Now})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			return s
		}
	}
	schema, dsn := pgtest.Schema(t), pgtest.DSN(t)
	return func(t *testing.T) store.Store {
		s, err := postgres.Open(context.Background(), postgres.Options{URL: dsn, Schema: schema, Dir: dir,
			InstallID: installID, MaxConns: 8, StartupTimeout: 30 * time.Second, Now: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
}

type env struct {
	t     *testing.T
	clock *storetest.Clock
	open  func(*testing.T) store.Store
	st    store.Store
	sums  *fakeSummaries
	agent string
	dest  string
}

func (e *env) newAgent(name string) string {
	a, err := e.st.Agents().Create(context.Background(), store.NewAgent{Name: name, URL: "http://" + name + ".example.test:5000"})
	if err != nil {
		e.t.Fatal(err)
	}
	return a.ID
}

// scheduler returns a scheduler on the env's store, summaries and clock.
func (e *env) scheduler(holder string) *Scheduler {
	return &Scheduler{Store: e.st, Summaries: e.sums, Holder: holder, Now: e.clock.Now}
}

// rule creates a rule at the clock's current time.
func (e *env) rule(in store.RuleInput) store.Rule {
	e.t.Helper()
	if in.Name == "" {
		in.Name = "synthetic rule"
	}
	in.Enabled = true
	if in.DestinationIDs == nil {
		in.DestinationIDs = []string{e.dest}
	}
	in, err := Normalize(in)
	if err != nil {
		e.t.Fatal(err)
	}
	r, err := e.st.AlertRules().Create(context.Background(), in)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// errorRule is a threshold rule on the error rate over a window of the
// given minutes, on the env's agent.
func (e *env) errorRule(windowMinutes int64, threshold float64) store.Rule {
	return e.rule(store.RuleInput{AgentID: e.agent, TriggerType: store.TriggerThreshold, SnapshotWindowMinutes: windowMinutes,
		Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: &threshold}}})
}

// step moves the clock to t and steps s; s must lead.
func (e *env) step(s *Scheduler, t time.Time) {
	e.t.Helper()
	e.clock.Set(t)
	lead, err := s.Step(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	if !lead {
		e.t.Fatalf("%s does not lead at %s", s.Holder, t)
	}
}

func (e *env) events(ruleID string) []store.AlertEvent {
	e.t.Helper()
	evs, err := e.st.AlertStates().Events(context.Background(), ruleID)
	if err != nil {
		e.t.Fatal(err)
	}
	return evs
}

func (e *env) state(ruleID string) store.AlertState {
	e.t.Helper()
	l, err := e.st.AlertStates().List(context.Background(), ruleID)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(l) != 1 {
		e.t.Fatalf("states = %+v, want one", l)
	}
	return l[0]
}

// traffic adds n requests with the given status per minute to the agent
// over [from, to), and covers those minutes.
func (e *env) traffic(agent string, from, to time.Time, n int, status int64) {
	for m := from; m.Before(to); m = m.Add(time.Minute) {
		for range n {
			e.sums.add(agent, m, rec(status, 40))
		}
	}
	e.sums.cover(agent, from, to)
}

func rec(status, durMs int64) analytics.Record {
	return analytics.Record{HasTime: true, Status: status, HasStatus: true, DurationMs: durMs, HasDuration: true,
		Format: "json", Service: "app@file", Router: "app@file", Host: "app.example.test", EntryPoint: "websecure",
		Path: "/synthetic", UserAgent: "curl"}
}

// fakeSummaries answers queries from per-minute summaries held in memory,
// as analytics.Service does from stored ones: a minute no record and no
// coverage touches is missing, and a window with a missing minute is not
// complete.
type fakeSummaries struct {
	mu      sync.Mutex
	minutes map[string]map[time.Time]*analytics.Summary
	covered map[string]map[time.Time]bool
	queries int
}

func newFakeSummaries() *fakeSummaries {
	return &fakeSummaries{minutes: map[string]map[time.Time]*analytics.Summary{}, covered: map[string]map[time.Time]bool{}}
}

func (f *fakeSummaries) add(agent string, minute time.Time, r analytics.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.minutes[agent] == nil {
		f.minutes[agent] = map[time.Time]*analytics.Summary{}
	}
	s := f.minutes[agent][minute]
	if s == nil {
		s = analytics.NewSummary()
		f.minutes[agent][minute] = s
	}
	s.Add(r)
}

func (f *fakeSummaries) cover(agent string, from, to time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.covered[agent] == nil {
		f.covered[agent] = map[time.Time]bool{}
	}
	for m := from; m.Before(to); m = m.Add(time.Minute) {
		f.covered[agent][m] = true
	}
}

func (f *fakeSummaries) Run(_ context.Context, q analytics.Query) (analytics.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries++
	res := analytics.Result{From: q.From, To: q.To, Bucket: time.Minute, Complete: true}
	for _, a := range q.AgentIDs {
		for m := q.From; m.Before(q.To); m = m.Add(time.Minute) {
			s, covered := f.minutes[a][m], f.covered[a][m]
			if !covered {
				res.Complete = false
			}
			if s == nil && !covered {
				continue
			}
			if res.Total == nil {
				res.Total = analytics.NewSummary()
			}
			if s != nil {
				res.Total.Merge(s)
			}
		}
	}
	return res, nil
}

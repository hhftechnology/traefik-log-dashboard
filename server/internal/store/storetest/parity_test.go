package storetest_test

// Parity tests: the same scripted operations on SQLite and PostgreSQL give
// the same results, the same order, the same UTC microsecond times and the
// same typed errors; failed changes leave nothing behind; concurrent
// changes serialize without lost updates; alert state survives restarts.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const installID = "0123456789abcdef0123456789abcdef"

// opener opens a store on one location; every call reopens the same one.
type opener func(t *testing.T) store.Store

type engine struct {
	name string
	// location returns an opener for a new, empty location whose stores
	// read the time from clock.
	location func(t *testing.T, clock *storetest.Clock) opener
}

func engines() []engine {
	return []engine{
		{"sqlite", func(t *testing.T, clock *storetest.Clock) opener {
			dir := t.TempDir()
			return func(t *testing.T) store.Store {
				t.Helper()
				s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID, Now: clock.Now})
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
		}},
		{"postgres", func(t *testing.T, clock *storetest.Clock) opener {
			dir, schema, dsn := t.TempDir(), pgtest.Schema(t), pgtest.DSN(t)
			return func(t *testing.T) store.Store {
				t.Helper()
				s, err := postgres.Open(context.Background(), postgres.Options{
					URL: dsn, Schema: schema, Dir: dir, InstallID: installID,
					MaxConns: 8, StartupTimeout: 30 * time.Second, Now: clock.Now,
				})
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
		}},
	}
}

// each runs fn once per engine on a new, open store.
func each(t *testing.T, fn func(t *testing.T, s store.Store, clock *storetest.Clock)) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			clock := &storetest.Clock{}
			clock.Set(t0)
			s := e.location(t, clock)(t)
			t.Cleanup(func() { _ = s.Close() })
			fn(t, s, clock)
		})
	}
}

// t0 is in a zone other than UTC and has nanoseconds, so the stores must
// convert and truncate it.
var t0 = time.Date(2026, 12, 23, 15, 30, 0, 123456789, time.FixedZone("IST", 5*3600+1800))

func at(d time.Duration) time.Time { return t0.Add(d) }

// errClass names the typed error err carries.
func errClass(err error) string {
	if err == nil {
		return "ok"
	}
	for _, e := range []error{store.ErrNotFound, store.ErrConflict, store.ErrInvalid, store.ErrImmutable,
		store.ErrIdentityMismatch, store.ErrSchemaTooNew, store.ErrUnavailable} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return "untyped: " + err.Error()
}

// checkTimes fails the test for any time in v that is not UTC or holds
// less than whole microseconds.
func checkTimes(t *testing.T, what string, v any) {
	t.Helper()
	var walk func(path string, rv reflect.Value)
	walk = func(path string, rv reflect.Value) {
		if !rv.IsValid() {
			return
		}
		if rv.CanInterface() {
			if tm, ok := rv.Interface().(time.Time); ok {
				if tm.IsZero() {
					return
				}
				if tm.Location() != time.UTC {
					t.Errorf("%s%s = %s is in %q, want UTC", what, path, tm, tm.Location())
				}
				if tm.Nanosecond()%1000 != 0 {
					t.Errorf("%s%s = %s holds nanoseconds", what, path, tm)
				}
				return
			}
		}
		switch rv.Kind() {
		case reflect.Pointer, reflect.Interface:
			if !rv.IsNil() {
				walk(path, rv.Elem())
			}
		case reflect.Slice, reflect.Array:
			for i := range rv.Len() {
				walk(fmt.Sprintf("%s[%d]", path, i), rv.Index(i))
			}
		case reflect.Struct:
			for i := range rv.NumField() {
				if rv.Type().Field(i).IsExported() {
					walk(path+"."+rv.Type().Field(i).Name, rv.Field(i))
				}
			}
		}
	}
	walk("", reflect.ValueOf(v))
}

// transcript records each operation's result, with the stores' random IDs
// replaced by stable names in the order they were created.
type transcript struct {
	t     *testing.T
	lines []string
	ids   []string
}

func (tr *transcript) id(id string) {
	if id != "" && !slices.Contains(tr.ids, id) {
		tr.ids = append(tr.ids, id)
	}
}

func (tr *transcript) add(op string, v any, err error) {
	tr.t.Helper()
	checkTimes(tr.t, op, v)
	line := op + " -> " + errClass(err)
	if err == nil && v != nil {
		data, jerr := json.Marshal(v)
		if jerr != nil {
			tr.t.Fatal(jerr)
		}
		line += " " + string(data)
	}
	tr.lines = append(tr.lines, line)
}

func (tr *transcript) String() string {
	out := strings.Join(tr.lines, "\n")
	for i, id := range tr.ids {
		out = strings.ReplaceAll(out, id, fmt.Sprintf("<id%d>", i+1))
	}
	return out
}

func ptr[T any](v T) *T { return &v }

// script runs the same operations on s and returns the transcript. No two
// records it creates share a creation time, so the order never depends on
// the random IDs.
func script(t *testing.T, s store.Store, clock *storetest.Clock) string {
	ctx := context.Background()
	tr := &transcript{t: t}

	clock.Set(at(0))
	a1, err := s.Agents().Create(ctx, store.NewAgent{Name: "edge", URL: "http://edge:5000", Token: "tok", Tags: []string{"b", "a"}})
	tr.add("agent create", a1, err)
	a2, err := s.Agents().Create(ctx, store.NewAgent{Name: "core", URL: "http://core:5000", Location: "off-site"})
	tr.add("agent create", a2, err)
	env, err := s.Agents().Create(ctx, store.NewAgent{ID: "env-1", Name: "env", URL: "http://env:5000", Source: store.SourceEnv})
	tr.add("agent create env", env, err)
	seen := time.Date(2026, 12, 23, 1, 2, 3, 987654321, time.FixedZone("PDT", -7*3600))
	u, err := s.Agents().Update(ctx, a1.ID, store.AgentPatch{LastSeen: &seen, Status: ptr("online")})
	tr.add("agent update last seen", u, err)
	list, err := s.Agents().List(ctx)
	tr.add("agent list", list, err)
	set, err := s.Selection().Set(ctx, "u1", []string{a1.ID})
	tr.add("selection set", set, err)
	sel, err := s.Selection().Get(ctx, "u1")
	tr.add("selection get", sel, err)

	var dests []store.Destination
	for i, typ := range []string{store.DestinationWebhook, store.DestinationDiscord, store.DestinationTelegram} {
		clock.Set(at(time.Duration(i+1) * time.Second))
		d, err := s.Destinations().Create(ctx, store.DestinationInput{Name: fmt.Sprint("d", i), Type: typ,
			URL: "https://example.test/hook/" + fmt.Sprint(i), Enabled: i != 1})
		tr.id(d.ID)
		tr.add("destination create", d, err)
		dests = append(dests, d)
	}
	clock.Set(at(10 * time.Second))
	d, err := s.Destinations().Update(ctx, dests[0].ID, store.DestinationInput{Name: "d0b", Type: store.DestinationWebhook, URL: "https://example.test/b", Enabled: true})
	tr.add("destination update", d, err)
	dl, err := s.Destinations().List(ctx)
	tr.add("destination list", dl, err)

	var rules []store.Rule
	for i := range 2 {
		clock.Set(at(time.Duration(20+i) * time.Second))
		in := store.RuleInput{Name: fmt.Sprint("rule", i), Enabled: true, AgentID: a1.ID,
			DestinationIDs: []string{dests[2].ID, dests[0].ID}, TriggerType: store.TriggerThreshold,
			Parameters: []store.RuleParameter{
				{Parameter: "error_rate", Enabled: true, Threshold: ptr(2.5)},
				{Parameter: "request_count", Enabled: false, Limit: ptr(int64(100))},
				{Parameter: "response_time", Enabled: true, Threshold: ptr(0.125)},
			}}
		r, err := s.AlertRules().Create(ctx, in)
		tr.id(r.ID)
		tr.add("rule create", r, err)
		rules = append(rules, r)
	}
	eval := time.Date(2026, 12, 23, 12, 0, 0, 999999999, time.FixedZone("CET", 3600))
	tr.add("rule mark evaluated", nil, s.AlertRules().MarkEvaluated(ctx, rules[0].ID, eval, &eval))
	tr.add("rule mark evaluated, not triggered", nil, s.AlertRules().MarkEvaluated(ctx, rules[0].ID, eval.Add(time.Minute), nil))
	rl, err := s.AlertRules().List(ctx)
	tr.add("rule list", rl, err)

	var dlv []store.Delivery
	for i, c := range []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute} {
		x, err := s.DeliveryHistory().Append(ctx, store.Delivery{RuleID: rules[0].ID, DestinationID: dests[0].ID,
			AgentID: a1.ID, Status: store.DeliverySuccess, Payload: fmt.Sprint(`{"n":`, i, `}`), CreatedAt: at(c)})
		tr.id(x.ID)
		tr.add("history append", x, err)
		dlv = append(dlv, x)
	}
	hl, err := s.DeliveryHistory().List(ctx, store.HistoryQuery{})
	tr.add("history list", hl, err)
	hl, err = s.DeliveryHistory().List(ctx, store.HistoryQuery{RuleID: rules[0].ID, Before: &dlv[2].CreatedAt, Limit: 1})
	tr.add("history list before, limit 1", hl, err)
	n, err := s.DeliveryHistory().Prune(ctx, at(150*time.Second))
	tr.add("history prune", n, err)

	clock.Set(at(time.Hour))
	tr.add("threshold set", nil, s.ThresholdState().Set(ctx, rules[0].ID, a1.ID, true))
	clock.Set(at(time.Hour + time.Second))
	tr.add("threshold set", nil, s.ThresholdState().Set(ctx, rules[0].ID, a2.ID, false))
	tl, err := s.ThresholdState().List(ctx, rules[0].ID)
	tr.add("threshold list", tl, err)

	for i := range 2 {
		clock.Set(at(2*time.Hour + time.Duration(i)*time.Second))
		sn, err := s.Snapshots().Put(ctx, store.Snapshot{RuleID: rules[0].ID, AgentID: a1.ID, MetricsJSON: `{"rps":1}`,
			WindowStart: at(time.Duration(i) * time.Minute), WindowEnd: at(time.Duration(i+5) * time.Minute),
			ExpiresAt: at(time.Duration(3+i) * time.Hour)})
		tr.id(sn.ID)
		tr.add("snapshot put", sn, err)
	}
	sl, err := s.Snapshots().ListForRule(ctx, rules[0].ID, at(2*time.Hour))
	tr.add("snapshot list", sl, err)
	n, err = s.Snapshots().PruneExpired(ctx, at(3*time.Hour+time.Minute))
	tr.add("snapshot prune", n, err)

	tr.add("setting set", nil, s.Settings().Set(ctx, "ui", []byte(`{"theme":"stone","n":[1,2]}`)))
	v, err := s.Settings().Get(ctx, "ui")
	tr.add("setting get", string(v), err)

	// The same failures give the same typed errors.
	_, err = s.Agents().Get(ctx, "agent-999")
	tr.add("agent get missing", nil, err)
	_, err = s.Agents().Create(ctx, store.NewAgent{ID: a1.ID, Name: "dup", URL: "http://dup"})
	tr.add("agent create duplicate", nil, err)
	_, err = s.Agents().Update(ctx, env.ID, store.AgentPatch{Name: ptr("renamed")})
	tr.add("agent rename env", nil, err)
	tr.add("agent delete env", nil, s.Agents().Delete(ctx, env.ID))
	_, err = s.Selection().Set(ctx, "u2", []string{"agent-999"})
	tr.add("selection set missing agent", nil, err)
	_, err = s.Selection().Get(ctx, "u2")
	tr.add("selection get unset", nil, err)
	_, err = s.Destinations().Update(ctx, "dst_missing", store.DestinationInput{Name: "x", Type: store.DestinationWebhook, URL: "https://x.test"})
	tr.add("destination update missing", nil, err)
	tr.add("destination delete missing", nil, s.Destinations().Delete(ctx, "dst_missing"))
	_, err = s.AlertRules().Create(ctx, store.RuleInput{Name: "bad", TriggerType: store.TriggerInterval, Interval: "5m",
		DestinationIDs: []string{"dst_missing"}})
	tr.add("rule create with missing destination", nil, err)
	tr.add("rule delete missing", nil, s.AlertRules().Delete(ctx, "rule_missing"))
	tr.add("rule mark evaluated missing", nil, s.AlertRules().MarkEvaluated(ctx, "rule_missing", at(0), nil))
	_, err = s.ThresholdState().Get(ctx, rules[1].ID, a1.ID)
	tr.add("threshold get unset", nil, err)
	_, err = s.Settings().Get(ctx, "missing")
	tr.add("setting get missing", nil, err)
	tr.add("setting set invalid json", nil, s.Settings().Set(ctx, "bad", []byte(`{`)))
	_, err = s.Setup().Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "hash"})
	tr.add("setup complete", nil, err)
	_, err = s.Setup().Complete(ctx, store.NewAdmin{Username: "admin2", PasswordHash: "hash"})
	tr.add("setup complete again", nil, err)
	tr.add("agent delete", nil, s.Agents().Delete(ctx, a1.ID))
	_, err = s.Selection().Get(ctx, "u1")
	tr.add("selection of deleted agent", nil, err)
	_, err = s.Agents().Get(ctx, a1.ID)
	tr.add("agent get deleted", nil, err)
	return tr.String()
}

// TestParityOrderingTimestamps runs one script on both engines and
// compares the transcripts: results, order, UTC microsecond times and
// typed errors must be identical.
func TestParityOrderingTimestamps(t *testing.T) {
	got := map[string]string{}
	each(t, func(t *testing.T, s store.Store, clock *storetest.Clock) {
		got[s.Engine()] = script(t, s, clock)
	})
	if t.Failed() {
		return
	}
	sq, pg := strings.Split(got["sqlite"], "\n"), strings.Split(got["postgres"], "\n")
	if len(sq) != len(pg) {
		t.Fatalf("transcripts differ in length: sqlite %d, postgres %d", len(sq), len(pg))
	}
	for i := range sq {
		if sq[i] != pg[i] {
			t.Errorf("step %d differs:\n sqlite:   %s\n postgres: %s", i+1, sq[i], pg[i])
		}
	}
	t.Logf("%d steps identical on both engines", len(sq))
}

// TestParityEqualTimesOrderByID creates records in the same microsecond.
// Both engines break the tie by ID in byte order.
func TestParityEqualTimesOrderByID(t *testing.T) {
	each(t, func(t *testing.T, s store.Store, _ *storetest.Clock) {
		ctx := context.Background()
		for i := range 6 {
			if _, err := s.Destinations().Create(ctx, store.DestinationInput{Name: fmt.Sprint("d", i), Type: store.DestinationWebhook, URL: "https://x.test"}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.AlertRules().Create(ctx, store.RuleInput{Name: fmt.Sprint("r", i), TriggerType: store.TriggerInterval, Interval: "5m"}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DeliveryHistory().Append(ctx, store.Delivery{AgentID: "a", Status: store.DeliveryFailed, CreatedAt: t0}); err != nil {
				t.Fatal(err)
			}
		}
		ds, err := s.Destinations().List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.IsSortedFunc(ds, func(a, b store.Destination) int { return strings.Compare(a.ID, b.ID) }) {
			t.Errorf("destinations with equal times not in ID order: %v", ids(ds, func(d store.Destination) string { return d.ID }))
		}
		rs, err := s.AlertRules().List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.IsSortedFunc(rs, func(a, b store.Rule) int { return strings.Compare(a.ID, b.ID) }) {
			t.Errorf("rules with equal times not in ID order: %v", ids(rs, func(r store.Rule) string { return r.ID }))
		}
		hs, err := s.DeliveryHistory().List(ctx, store.HistoryQuery{})
		if err != nil {
			t.Fatal(err)
		}
		// Newest first, so equal times come in descending ID order.
		if !slices.IsSortedFunc(hs, func(a, b store.Delivery) int { return strings.Compare(b.ID, a.ID) }) {
			t.Errorf("history with equal times not in descending ID order: %v", ids(hs, func(d store.Delivery) string { return d.ID }))
		}
	})
}

func ids[T any](xs []T, id func(T) string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = id(x)
	}
	return out
}

// TestParityTransactionsRollback makes multi-step changes fail part way.
// Neither engine keeps any part of them.
func TestParityTransactionsRollback(t *testing.T) {
	each(t, func(t *testing.T, s store.Store, _ *storetest.Clock) {
		ctx := context.Background()
		d, err := s.Destinations().Create(ctx, store.DestinationInput{Name: "d", Type: store.DestinationWebhook, URL: "https://x.test"})
		if err != nil {
			t.Fatal(err)
		}
		params := []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: ptr(1.0)}, {Parameter: "request_count", Limit: ptr(int64(9))}}
		_, err = s.AlertRules().Create(ctx, store.RuleInput{Name: "half", TriggerType: store.TriggerThreshold,
			DestinationIDs: []string{d.ID, "dst_missing"}, Parameters: params})
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("create with a missing destination = %v, want ErrNotFound", err)
		}
		if rs, err := s.AlertRules().List(ctx); err != nil || len(rs) != 0 {
			t.Fatalf("rules after a failed create = %+v, %v; want none", rs, err)
		}
		r, err := s.AlertRules().Create(ctx, store.RuleInput{Name: "whole", TriggerType: store.TriggerThreshold,
			DestinationIDs: []string{d.ID}, Parameters: params})
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.AlertRules().Update(ctx, r.ID, store.RuleInput{Name: "changed", TriggerType: store.TriggerThreshold,
			DestinationIDs: []string{d.ID, "dst_missing"},
			Parameters:     []store.RuleParameter{{Parameter: "response_time", Enabled: true, Threshold: ptr(3.0)}}})
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("update with a missing destination = %v, want ErrNotFound", err)
		}
		got, err := s.AlertRules().Get(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, r) {
			t.Fatalf("rule after a failed update:\n got  %+v\n want %+v", got, r)
		}
	})
}

// TestParityConcurrentChanges races changes to one agent and one rule.
// Patches to different agent fields both survive; the rule ends as one
// whole update, never a mix, and keeps its last trigger time.
func TestParityConcurrentChanges(t *testing.T) {
	each(t, func(t *testing.T, s store.Store, _ *storetest.Clock) {
		ctx := context.Background()
		a, err := s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"})
		if err != nil {
			t.Fatal(err)
		}
		for round := range 40 {
			if _, err := s.Agents().Update(ctx, a.ID, store.AgentPatch{Status: ptr("checking"), Description: ptr("")}); err != nil {
				t.Fatal(err)
			}
			status, desc := fmt.Sprint("status-", round), fmt.Sprint("desc-", round)
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, 2)
			wg.Go(func() {
				<-start
				_, errs[0] = s.Agents().Update(ctx, a.ID, store.AgentPatch{Status: &status})
			})
			wg.Go(func() {
				<-start
				_, errs[1] = s.Agents().Update(ctx, a.ID, store.AgentPatch{Description: &desc})
			})
			close(start)
			wg.Wait()
			if err := errors.Join(errs...); err != nil {
				t.Fatal(err)
			}
			got, err := s.Agents().Get(ctx, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != status || got.Description != desc {
				t.Fatalf("round %d: agent has status %q and description %q, want %q and %q: an update was lost",
					round, got.Status, got.Description, status, desc)
			}
		}

		d, err := s.Destinations().Create(ctx, store.DestinationInput{Name: "d", Type: store.DestinationWebhook, URL: "https://x.test"})
		if err != nil {
			t.Fatal(err)
		}
		input := func(i int) store.RuleInput {
			in := store.RuleInput{Name: fmt.Sprint("rule-", i), TriggerType: store.TriggerThreshold, AgentID: a.ID,
				DestinationIDs: []string{}}
			if i%2 == 0 {
				in.DestinationIDs = []string{d.ID}
			}
			for j := range i%3 + 1 {
				in.Parameters = append(in.Parameters, store.RuleParameter{Parameter: fmt.Sprintf("p-%d-%d", i, j), Enabled: true, Threshold: ptr(float64(j))})
			}
			return in
		}
		r, err := s.AlertRules().Create(ctx, input(0))
		if err != nil {
			t.Fatal(err)
		}
		triggered := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
		if err := s.AlertRules().MarkEvaluated(ctx, r.ID, triggered, &triggered); err != nil {
			t.Fatal(err)
		}
		const n = 12
		var wg sync.WaitGroup
		errs := make(chan error, 2*n)
		start := make(chan struct{})
		for i := 1; i <= n; i++ {
			wg.Go(func() {
				<-start
				_, err := s.AlertRules().Update(ctx, r.ID, input(i))
				errs <- err
			})
			wg.Go(func() {
				<-start
				errs <- s.AlertRules().MarkEvaluated(ctx, r.ID, triggered.Add(time.Duration(i)*time.Minute), nil)
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.AlertRules().Get(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		var i int
		if _, err := fmt.Sscanf(got.Name, "rule-%d", &i); err != nil || i < 1 || i > n {
			t.Fatalf("rule name after the race = %q", got.Name)
		}
		want := input(i)
		if len(got.DestinationIDs) != len(want.DestinationIDs) || !slices.Equal(got.DestinationIDs, want.DestinationIDs) && len(want.DestinationIDs) > 0 {
			t.Fatalf("rule %q has destinations %v, want %v: a mix of updates", got.Name, got.DestinationIDs, want.DestinationIDs)
		}
		if !reflect.DeepEqual(got.Parameters, want.Parameters) {
			t.Fatalf("rule %q has parameters %+v, want %+v: a mix of updates", got.Name, got.Parameters, want.Parameters)
		}
		if got.LastTriggeredAt == nil || !got.LastTriggeredAt.Equal(triggered) {
			t.Fatalf("last triggered = %v, want %s kept through the updates", got.LastTriggeredAt, triggered)
		}
		if got.LastEvaluatedAt == nil || got.LastEvaluatedAt.Before(triggered.Add(time.Minute)) {
			t.Fatalf("last evaluated = %v, want one of the raced evaluations", got.LastEvaluatedAt)
		}
	})
}

// TestAlertStateAcrossRestart keeps threshold state and rule evaluation
// times through two reopenings on both engines, including a change made
// between them.
func TestAlertStateAcrossRestart(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			ctx := context.Background()
			clock := &storetest.Clock{}
			clock.Set(t0)
			open := e.location(t, clock)
			s := open(t)
			a, err := s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"})
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.AlertRules().Create(ctx, store.RuleInput{Name: "r", TriggerType: store.TriggerThreshold, AgentID: a.ID,
				Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: ptr(5.0)}}})
			if err != nil {
				t.Fatal(err)
			}
			clock.Set(at(time.Minute))
			if err := s.ThresholdState().Set(ctx, r.ID, a.ID, true); err != nil {
				t.Fatal(err)
			}
			trig := at(time.Minute + 123456789*time.Nanosecond)
			if err := s.AlertRules().MarkEvaluated(ctx, r.ID, trig, &trig); err != nil {
				t.Fatal(err)
			}
			wantTh, err := s.ThresholdState().Get(ctx, r.ID, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantRule, err := s.AlertRules().Get(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			for i := range 2 {
				s := open(t)
				th, err := s.ThresholdState().Get(ctx, r.ID, a.ID)
				if err != nil || !reflect.DeepEqual(th, wantTh) {
					t.Fatalf("reopen %d: threshold = %+v, %v; want %+v", i+1, th, err, wantTh)
				}
				got, err := s.AlertRules().Get(ctx, r.ID)
				if err != nil || !reflect.DeepEqual(got, wantRule) {
					t.Fatalf("reopen %d: rule = %+v, %v; want %+v", i+1, got, err, wantRule)
				}
				checkTimes(t, "rule", got)
				if got.LastTriggeredAt == nil || !got.LastTriggeredAt.Equal(trig.Truncate(time.Microsecond)) {
					t.Fatalf("reopen %d: last triggered = %v, want %s", i+1, got.LastTriggeredAt, trig.UTC().Truncate(time.Microsecond))
				}
				if i == 0 {
					clock.Set(at(time.Hour))
					if err := s.ThresholdState().Set(ctx, r.ID, a.ID, false); err != nil {
						t.Fatal(err)
					}
					if wantTh, err = s.ThresholdState().Get(ctx, r.ID, a.ID); err != nil || wantTh.Breached {
						t.Fatalf("cleared threshold = %+v, %v", wantTh, err)
					}
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

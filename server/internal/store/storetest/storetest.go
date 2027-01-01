// Package storetest is the contract suite every store engine must pass.
// An engine's test calls Run with a factory that returns a new, empty
// store, and RunRestart with an opener that reopens one location.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Factory returns a new, empty, open store. It registers its own cleanup.
type Factory func(t *testing.T) store.Store

// Run runs the contract suite against stores from f, one subtest per
// domain. Call it from the engine's TestStoreContract.
func Run(t *testing.T, f Factory) {
	for _, c := range []struct {
		name string
		fn   func(*testing.T, store.Store)
	}{
		{"Agents", testAgents},
		{"EnvAgentImmutable", testEnvAgentImmutable},
		{"EnvAgentSync", testEnvAgentSync},
		{"Selection", testSelection},
		{"AgentManagement", testAgentManagement},
		{"AgentBulk", testAgentBulk},
		{"AgentImport", testAgentImport},
		{"Destinations", testDestinations},
		{"RulesWithOrderedParameters", testRules},
		{"DeliveryHistory", testHistory},
		{"ThresholdState", testThreshold},
		{"Snapshots", testSnapshots},
		{"AlertState", testAlertState},
		{"AlertStateConcurrentOneWins", testAlertStateConcurrent},
		{"AlertRunsOneActive", testAlertRuns},
		{"SchedulerLease", testSchedulerLease},
		{"Settings", testSettings},
		{"SetupOnce", testSetupOnce},
		{"SetupConcurrentOneWins", testSetupConcurrent},
		{"UsersCRUD", testUsersCRUD},
		{"SessionsLifecycle", testSessionsLifecycle},
		{"APITokensLifecycle", testAPITokensLifecycle},
		{"SecondFactorsTOTP", testSecondFactorsTOTP},
		{"RecoveryCodes", testRecoveryCodes},
		{"AgentGrants", testAccess},
		{"OIDCIdentities", testOIDCIdentities},
		{"OIDCPendingOnce", testOIDCPendingOnce},
		{"OIDCAppCodes", testOIDCAppCodes},
		{"IngestProgress", testIngestProgress},
		{"IngestRollback", testIngestRollback},
		{"Summaries", testSummaries},
		{"Prune", testPrune},
		{"GeoSummaries", testGeoSummaries},
		{"GeoPrune", testGeoPrune},
		{"AuditLog", testAuditLog},
		{"AuditInWriteTransaction", testAuditInWrite},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.fn(t, f(t))
		})
	}
}

// RunSetupRestart completes setup, closes the store, and checks that the
// completion and the administrator survive a reopening and still block a
// second setup. open must return a store on the same location every time;
// RunSetupRestart closes each one.
func RunSetupRestart(t *testing.T, open func(t *testing.T) store.Store) {
	ctx := context.Background()
	s := open(t)
	if st := must(s.Setup().State(ctx))(t); st.Completed() {
		t.Fatalf("new store reports setup completed: %+v", st)
	}
	ok(t, s.Close())
	s = open(t)
	if st := must(s.Setup().State(ctx))(t); st.Completed() {
		t.Fatalf("reopened store reports setup completed before it was: %+v", st)
	}
	u := must(s.Setup().Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "hash"}))(t)
	ok(t, s.Close())
	s = open(t)
	st := must(s.Setup().State(ctx))(t)
	if !st.Completed() || st.AdminUserID != u.ID {
		t.Fatalf("after reopen state = %+v, want completed by %s", st, u.ID)
	}
	isErr(t, store.ErrConflict)(s.Setup().Complete(ctx, store.NewAdmin{Username: "other", PasswordHash: "hash"}))
	ok(t, s.Close())
}

// RunRestart creates a rule and a selection, closes the store, and checks
// that both survive two reopenings. open must return a store on the same
// location every time; RunRestart closes each one.
func RunRestart(t *testing.T, open func(t *testing.T) store.Store) {
	ctx := context.Background()
	s := open(t)
	a := must(s.Agents().Create(ctx, store.NewAgent{Name: "edge", URL: "http://edge:5000"}))(t)
	r := must(s.AlertRules().Create(ctx, ruleInput(a.ID)))(t)
	must(s.Selection().Set(ctx, "u1", []string{a.ID}))(t)
	ok(t, s.Close())
	for i := range 2 {
		s := open(t)
		got := must(s.AlertRules().Get(ctx, r.ID))(t)
		if got.Name != r.Name || len(got.Parameters) != len(r.Parameters) {
			t.Fatalf("reopen %d: rule = %+v, want %+v", i+1, got, r)
		}
		if sel := must(s.Selection().Get(ctx, "u1"))(t); !slices.Equal(sel.AgentIDs, []string{a.ID}) {
			t.Fatalf("reopen %d: selection = %+v, want %q", i+1, sel, a.ID)
		}
		ok(t, s.Close())
	}
}

func testAgents(t *testing.T, s store.Store) {
	ctx := context.Background()
	ag := s.Agents()
	a1 := must(ag.Create(ctx, store.NewAgent{Name: "one", URL: "http://one:5000", Token: "secret", Tags: []string{"a", "b"}}))(t)
	a2 := must(ag.Create(ctx, store.NewAgent{Name: "two", URL: "http://two:5000", Location: "off-site"}))(t)
	if a1.ID != "agent-001" || a1.Number != 1 || a2.ID != "agent-002" || a2.Number != 2 {
		t.Fatalf("ids = %s/%d, %s/%d", a1.ID, a1.Number, a2.ID, a2.Number)
	}
	if a1.Source != store.SourceUser || a1.Location != "on-site" || a1.Status != "checking" || !a1.HasToken || a2.HasToken {
		t.Fatalf("defaults wrong: %+v %+v", a1, a2)
	}
	if !slices.Equal(a1.Tags, []string{"a", "b"}) {
		t.Fatalf("tags = %v", a1.Tags)
	}
	isErr(t, store.ErrConflict)(ag.Create(ctx, store.NewAgent{ID: a1.ID, Name: "dup", URL: "http://x"}))
	isErr(t, store.ErrInvalid)(ag.Create(ctx, store.NewAgent{Name: "", URL: "http://x"}))
	isErr(t, store.ErrInvalid)(ag.Create(ctx, store.NewAgent{Name: "x", URL: "http://x", Location: "moon"}))

	tok := must(ag.Credential(ctx, a1.ID))(t)
	if tok != "secret" {
		t.Fatalf("credential = %q", tok)
	}
	seen := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	name, tags := "uno", []string{"z"}
	u := must(ag.Update(ctx, a1.ID, store.AgentPatch{Name: &name, Tags: &tags, LastSeen: &seen}))(t)
	if u.Name != "uno" || !slices.Equal(u.Tags, tags) || u.LastSeen == nil || !u.LastSeen.Equal(seen.Truncate(time.Microsecond)) {
		t.Fatalf("updated = %+v", u)
	}
	list := must(ag.List(ctx))(t)
	if len(list) != 2 || list[0].ID != a1.ID || list[1].ID != a2.ID {
		t.Fatalf("list = %+v", list)
	}
	isErr(t, store.ErrNotFound)(ag.Update(ctx, "nope", store.AgentPatch{Name: &name}))
	ok(t, ag.Delete(ctx, a2.ID))
	isErr(t, store.ErrNotFound)(ag.Get(ctx, a2.ID))
	if err := ag.Delete(ctx, a2.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	a3 := must(ag.Create(ctx, store.NewAgent{Name: "three", URL: "http://three"}))(t)
	if a3.Number != 2 {
		t.Fatalf("next number after delete = %d, want 2 (max+1)", a3.Number)
	}
}

func testEnvAgentImmutable(t *testing.T, s store.Store) {
	ctx := context.Background()
	ag := s.Agents()
	e := must(ag.Create(ctx, store.NewAgent{ID: "agent-env-edge", Name: "edge", URL: "http://edge", Source: store.SourceEnv}))(t)
	name := "renamed"
	isErr(t, store.ErrImmutable)(ag.Update(ctx, e.ID, store.AgentPatch{Name: &name}))
	status, seen := "online", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	u := must(ag.Update(ctx, e.ID, store.AgentPatch{Status: &status, LastSeen: &seen}))(t)
	if u.Status != "online" || u.Name != "edge" || u.LastSeen == nil || !u.LastSeen.Equal(seen) {
		t.Fatalf("env update = %+v", u)
	}
	if err := ag.Delete(ctx, e.ID); !errors.Is(err, store.ErrImmutable) {
		t.Fatalf("delete env agent = %v, want ErrImmutable", err)
	}
}

func testSelection(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := must(s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"}))(t)
	b := must(s.Agents().Create(ctx, store.NewAgent{Name: "b", URL: "http://b"}))(t)
	c := must(s.Agents().Create(ctx, store.NewAgent{Name: "c", URL: "http://c"}))(t)
	sel := s.Selection()
	isErr(t, store.ErrNotFound)(sel.Get(ctx, "u1"))
	must(sel.Set(ctx, "u1", []string{a.ID}))(t)
	must(sel.Set(ctx, "u2", []string{b.ID, c.ID}))(t)
	set := must(sel.Set(ctx, "u1", []string{c.ID, b.ID}))(t)
	got := must(sel.Get(ctx, "u1"))(t)
	if !slices.Equal(got.AgentIDs, []string{c.ID, b.ID}) || !got.UpdatedAt.Equal(set.UpdatedAt) || got.UpdatedAt.IsZero() {
		t.Fatalf("u1 = %+v, set returned %+v", got, set)
	}
	// Each user keeps their own selection.
	if got := must(sel.Get(ctx, "u2"))(t); !slices.Equal(got.AgentIDs, []string{b.ID, c.ID}) {
		t.Fatalf("u2 = %+v", got)
	}
	isErr(t, store.ErrNotFound)(sel.Set(ctx, "u1", []string{a.ID, "missing"}))
	if got := must(sel.Get(ctx, "u1"))(t); !slices.Equal(got.AgentIDs, []string{c.ID, b.ID}) {
		t.Fatalf("u1 after a refused set = %+v", got)
	}
	isErr(t, store.ErrInvalid)(sel.Set(ctx, "u1", []string{a.ID, a.ID}))
	isErr(t, store.ErrInvalid)(sel.Set(ctx, "", []string{a.ID}))
	// Removing an agent takes it out of every selection; the rest stays.
	ok(t, s.Agents().Delete(ctx, b.ID))
	if got := must(sel.Get(ctx, "u2"))(t); !slices.Equal(got.AgentIDs, []string{c.ID}) {
		t.Fatalf("u2 after delete = %+v", got)
	}
	// An empty selection is kept as one.
	must(sel.Set(ctx, "u2", nil))(t)
	if got := must(sel.Get(ctx, "u2"))(t); got.AgentIDs == nil || len(got.AgentIDs) != 0 || got.UpdatedAt.IsZero() {
		t.Fatalf("empty selection = %+v", got)
	}
	ok(t, sel.Clear(ctx, "u1"))
	isErr(t, store.ErrNotFound)(sel.Get(ctx, "u1"))
}

func testDestinations(t *testing.T, s store.Store) {
	ctx := context.Background()
	d := s.Destinations()
	in := store.DestinationInput{Name: "ops", Type: store.DestinationDiscord, URL: "https://discord.example/x", Enabled: true}
	c := must(d.Create(ctx, in))(t)
	if c.ID == "" || c.CreatedAt.IsZero() || !c.Enabled || c.Type != store.DestinationDiscord {
		t.Fatalf("created = %+v", c)
	}
	isErr(t, store.ErrInvalid)(d.Create(ctx, store.DestinationInput{Name: "x", Type: "pager", URL: "u"}))
	in.Name, in.Enabled = "ops-2", false
	u := must(d.Update(ctx, c.ID, in))(t)
	if u.Name != "ops-2" || u.Enabled || !u.CreatedAt.Equal(c.CreatedAt) {
		t.Fatalf("updated = %+v", u)
	}
	if l := must(d.List(ctx))(t); len(l) != 1 {
		t.Fatalf("list = %+v", l)
	}
	ok(t, d.Delete(ctx, c.ID))
	isErr(t, store.ErrNotFound)(d.Get(ctx, c.ID))
	isErr(t, store.ErrNotFound)(d.Update(ctx, c.ID, in))

	// A sealed secret, its key, the Telegram chat and the redacted target
	// round-trip; Create keeps a given ID.
	tg := store.DestinationInput{ID: "dst_given", Name: "tg", Type: store.DestinationTelegram, URL: "v4s1.sealed",
		Enabled: true, ChatID: "-100123", SecretKeyID: "k1-aaaa", Target: "https://api.telegram.org/bot****"}
	g := must(d.Create(ctx, tg))(t)
	if g.ID != "dst_given" || g.ChatID != "-100123" || g.SecretKeyID != "k1-aaaa" || g.Target != tg.Target || g.URL != tg.URL {
		t.Fatalf("sealed destination = %+v", g)
	}
	must(d.Create(ctx, store.DestinationInput{Name: "plain", Type: store.DestinationWebhook, URL: "https://h/1", Enabled: true}))(t)
	// Slack and Apprise destinations are kept like a webhook's.
	for _, typ := range []string{store.DestinationSlack, store.DestinationApprise} {
		if got := must(d.Create(ctx, store.DestinationInput{Name: typ, Type: typ, URL: "https://h/" + typ, Enabled: true,
			Target: "https://h/…/****"}))(t); got.Type != typ || got.Target != "https://h/…/****" {
			t.Fatalf("%s destination = %+v", typ, got)
		}
	}
	tg.SecretKeyID, tg.ChatID = "k1-bbbb", "@room"
	if u := must(d.Update(ctx, g.ID, tg))(t); u.SecretKeyID != "k1-bbbb" || u.ChatID != "@room" {
		t.Fatalf("updated sealed destination = %+v", u)
	}
	for key, want := range map[string]int{"": 1, "k1-bbbb": 0, "k1-aaaa": 1} {
		if n := must(d.SecretsNotUnder(ctx, key))(t); n != want {
			t.Fatalf("SecretsNotUnder(%q) = %d, want %d", key, n, want)
		}
	}
}

func ruleInput(agentID string, dests ...string) store.RuleInput {
	lim, th := int64(10), 2.5
	return store.RuleInput{
		Name: "errors", Enabled: true, AgentID: agentID, DestinationIDs: dests,
		TriggerType: store.TriggerThreshold,
		Parameters: []store.RuleParameter{
			{Parameter: "error_rate", Enabled: true, Threshold: &th},
			{Parameter: "top_ips", Enabled: false, Limit: &lim},
			{Parameter: "requests", Enabled: true},
		},
	}
}

func testRules(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := must(s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"}))(t)
	d1 := must(s.Destinations().Create(ctx, store.DestinationInput{Name: "d1", Type: store.DestinationWebhook, URL: "https://h/1", Enabled: true}))(t)
	d2 := must(s.Destinations().Create(ctx, store.DestinationInput{Name: "d2", Type: store.DestinationTelegram, URL: "https://h/2", Enabled: true}))(t)
	rs := s.AlertRules()
	r := must(rs.Create(ctx, ruleInput(a.ID, d2.ID, d1.ID)))(t)
	if r.SnapshotWindowMinutes != 5 || r.ConditionOperator != store.ConditionAny || !slices.Equal(r.DestinationIDs, []string{d2.ID, d1.ID}) {
		t.Fatalf("created = %+v", r)
	}
	got := must(rs.Get(ctx, r.ID))(t)
	var names []string
	for _, p := range got.Parameters {
		names = append(names, p.Parameter)
	}
	if !slices.Equal(names, []string{"error_rate", "top_ips", "requests"}) ||
		*got.Parameters[0].Threshold != 2.5 || *got.Parameters[1].Limit != 10 || got.Parameters[1].Enabled ||
		got.Parameters[2].Limit != nil || got.Parameters[2].Threshold != nil {
		t.Fatalf("parameters = %+v", got.Parameters)
	}
	isErr(t, store.ErrInvalid)(rs.Create(ctx, store.RuleInput{Name: "x", TriggerType: "sometimes"}))
	isErr(t, store.ErrNotFound)(rs.Create(ctx, ruleInput(a.ID, "missing-destination")))

	in := ruleInput("", d1.ID)
	in.Parameters = in.Parameters[2:]
	in.ConditionOperator = store.ConditionAll
	u := must(rs.Update(ctx, r.ID, in))(t)
	if u.AgentID != "" || len(u.Parameters) != 1 || !slices.Equal(u.DestinationIDs, []string{d1.ID}) || u.ConditionOperator != store.ConditionAll || !u.CreatedAt.Equal(r.CreatedAt) {
		t.Fatalf("updated = %+v", u)
	}
	ev, tr := time.Date(2026, 12, 3, 1, 2, 3, 0, time.UTC), time.Date(2026, 12, 3, 1, 2, 0, 0, time.UTC)
	ok(t, rs.MarkEvaluated(ctx, r.ID, ev, &tr))
	ok(t, rs.MarkEvaluated(ctx, r.ID, ev.Add(time.Minute), nil))
	got = must(rs.Get(ctx, r.ID))(t)
	if !got.LastEvaluatedAt.Equal(ev.Add(time.Minute)) || !got.LastTriggeredAt.Equal(tr) {
		t.Fatalf("marks = %v %v", got.LastEvaluatedAt, got.LastTriggeredAt)
	}
	ok(t, s.Destinations().Delete(ctx, d1.ID))
	if got := must(rs.Get(ctx, r.ID))(t); len(got.DestinationIDs) != 0 {
		t.Fatalf("destinations after delete = %v", got.DestinationIDs)
	}
	ok(t, rs.Delete(ctx, r.ID))
	isErr(t, store.ErrNotFound)(rs.Get(ctx, r.ID))
	if l := must(rs.List(ctx))(t); len(l) != 0 {
		t.Fatalf("list = %+v", l)
	}
}

func testHistory(t *testing.T, s store.Store) {
	ctx := context.Background()
	r := must(s.AlertRules().Create(ctx, ruleInput("")))(t)
	h := s.DeliveryHistory()
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		must(h.Append(ctx, store.Delivery{RuleID: r.ID, AgentID: "agent-001", Status: store.DeliverySuccess, Payload: "{}", CreatedAt: base.Add(time.Duration(i) * time.Hour)}))(t)
	}
	f := must(h.Append(ctx, store.Delivery{Status: store.DeliveryFailed, ErrorMessage: "timeout", Payload: "{}", CreatedAt: base.Add(5 * time.Hour)}))(t)
	isErr(t, store.ErrInvalid)(h.Append(ctx, store.Delivery{Status: "maybe", Payload: "{}"}))
	all := must(h.List(ctx, store.HistoryQuery{}))(t)
	if len(all) != 4 || all[0].ID != f.ID || all[0].ErrorMessage != "timeout" {
		t.Fatalf("list = %+v", all)
	}
	before := base.Add(2 * time.Hour)
	page := must(h.List(ctx, store.HistoryQuery{RuleID: r.ID, Before: &before, Limit: 1}))(t)
	if len(page) != 1 || !page[0].CreatedAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("page = %+v", page)
	}
	ok(t, s.AlertRules().Delete(ctx, r.ID))
	if l := must(h.List(ctx, store.HistoryQuery{}))(t); len(l) != 4 || l[3].RuleID != "" {
		t.Fatalf("after rule delete = %+v", l)
	}
	if n := must(h.Prune(ctx, base.Add(2*time.Hour)))(t); n != 2 {
		t.Fatalf("pruned %d, want 2", n)
	}
}

func testThreshold(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := must(s.Agents().Create(ctx, store.NewAgent{Name: "a", URL: "http://a"}))(t)
	r := must(s.AlertRules().Create(ctx, ruleInput("")))(t)
	ts := s.ThresholdState()
	isErr(t, store.ErrNotFound)(ts.Get(ctx, r.ID, a.ID))
	ok(t, ts.Set(ctx, r.ID, a.ID, true))
	if g := must(ts.Get(ctx, r.ID, a.ID))(t); !g.Breached || g.UpdatedAt.IsZero() {
		t.Fatalf("get = %+v", g)
	}
	ok(t, ts.Set(ctx, r.ID, a.ID, false))
	if l := must(ts.List(ctx, r.ID))(t); len(l) != 1 || l[0].Breached {
		t.Fatalf("list = %+v", l)
	}
	if err := ts.Set(ctx, r.ID, "missing", true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("set for missing agent = %v", err)
	}
	ok(t, s.Agents().Delete(ctx, a.ID))
	if l := must(ts.List(ctx, r.ID))(t); len(l) != 0 {
		t.Fatalf("after agent delete = %+v", l)
	}
}

func testSnapshots(t *testing.T, s store.Store) {
	ctx := context.Background()
	r := must(s.AlertRules().Create(ctx, ruleInput("")))(t)
	sn := s.Snapshots()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for i, exp := range []time.Duration{-time.Minute, time.Hour, 2 * time.Hour} {
		start := now.Add(time.Duration(i) * time.Minute)
		must(sn.Put(ctx, store.Snapshot{RuleID: r.ID, MetricsJSON: `{"n":1}`, WindowStart: start, WindowEnd: start.Add(5 * time.Minute), ExpiresAt: now.Add(exp)}))(t)
	}
	l := must(sn.ListForRule(ctx, r.ID, now))(t)
	if len(l) != 2 || !l[0].WindowStart.After(l[1].WindowStart) || l[0].MetricsJSON != `{"n":1}` {
		t.Fatalf("list = %+v", l)
	}
	isErr(t, store.ErrNotFound)(sn.Put(ctx, store.Snapshot{RuleID: "missing", MetricsJSON: "{}", ExpiresAt: now}))
	if n := must(sn.PruneExpired(ctx, now))(t); n != 1 {
		t.Fatalf("pruned %d", n)
	}
	ok(t, s.AlertRules().Delete(ctx, r.ID))
	if l := must(sn.ListForRule(ctx, r.ID, now))(t); len(l) != 0 {
		t.Fatalf("after rule delete = %+v", l)
	}
}

func testSettings(t *testing.T, s store.Store) {
	ctx := context.Background()
	st := s.Settings()
	isErr(t, store.ErrNotFound)(st.Get(ctx, "ui"))
	ok(t, st.Set(ctx, "ui", []byte(`{"theme":"dark"}`)))
	ok(t, st.Set(ctx, "ui", []byte(`{"theme":"light"}`)))
	if v := must(st.Get(ctx, "ui"))(t); string(v) != `{"theme":"light"}` {
		t.Fatalf("value = %s", v)
	}
	if err := st.Set(ctx, "ui", []byte(`{bad`)); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("invalid json = %v", err)
	}
	ok(t, st.Delete(ctx, "ui"))
	isErr(t, store.ErrNotFound)(st.Get(ctx, "ui"))
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("ping = %v", err)
	}
}

func testSetupOnce(t *testing.T, s store.Store) {
	ctx := context.Background()
	su := s.Setup()
	st := must(su.State(ctx))(t)
	if st.Completed() || st.AdminUserID != "" {
		t.Fatalf("empty store state = %+v, want not completed", st)
	}
	isErr(t, store.ErrInvalid)(su.Complete(ctx, store.NewAdmin{Username: " ", PasswordHash: "hash"}))
	isErr(t, store.ErrInvalid)(su.Complete(ctx, store.NewAdmin{Username: "admin"}))
	if must(su.State(ctx))(t).Completed() {
		t.Fatal("refused input completed setup")
	}
	before := time.Now().UTC().Add(-time.Second)
	u := must(su.Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "hash"}))(t)
	if u.ID == "" || u.Username != "admin" || u.Role != store.RoleAdmin || u.Disabled || u.CreatedAt.Before(before) {
		t.Fatalf("admin = %+v", u)
	}
	st = must(su.State(ctx))(t)
	if !st.Completed() || st.AdminUserID != u.ID || !st.CompletedAt.Equal(u.CreatedAt) {
		t.Fatalf("state after setup = %+v, want completed by %s at %v", st, u.ID, u.CreatedAt)
	}
	isErr(t, store.ErrConflict)(su.Complete(ctx, store.NewAdmin{Username: "second", PasswordHash: "hash"}))
	isErr(t, store.ErrConflict)(su.Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "hash"}))
	if got := must(su.State(ctx))(t); got != st {
		t.Fatalf("state changed after a refused setup: %+v, want %+v", got, st)
	}
}

func testSetupConcurrent(t *testing.T, s store.Store) {
	ctx := context.Background()
	const n = 20
	var wg sync.WaitGroup
	errs := make([]error, n)
	users := make([]store.User, n)
	for i := range n {
		wg.Go(func() {
			users[i], errs[i] = s.Setup().Complete(ctx, store.NewAdmin{Username: fmt.Sprintf("admin%d", i), PasswordHash: "hash"})
		})
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won >= 0:
			t.Fatalf("callers %d and %d both completed setup", won, i)
		case err == nil:
			won = i
		case !errors.Is(err, store.ErrConflict):
			t.Fatalf("caller %d: %v, want ErrConflict", i, err)
		}
	}
	if won < 0 {
		t.Fatal("no caller completed setup")
	}
	if st := must(s.Setup().State(ctx))(t); st.AdminUserID != users[won].ID {
		t.Fatalf("admin = %q, want %q", st.AdminUserID, users[won].ID)
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func isErr(t *testing.T, want error) func(any, error) {
	return func(_ any, err error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("err = %v, want %v", err, want)
		}
	}
}

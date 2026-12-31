package alerts_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/alerts"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const historyInstall = "fedcba9876543210fedcba9876543210"

var historyDay = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

// hx is a store on one engine with a clock the test sets and two agents.
type hx struct {
	t      *testing.T
	st     store.Store
	clock  *storetest.Clock
	agentA string
	agentB string
	prev   map[string]time.Time
}

// eachEngine runs fn on SQLite and on PostgreSQL.
func eachEngine(t *testing.T, fn func(t *testing.T, h *hx)) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			clock := &storetest.Clock{}
			clock.Set(historyDay.Add(12 * time.Hour))
			h := &hx{t: t, clock: clock, prev: map[string]time.Time{}}
			h.st = openHistoryStore(t, engine, clock)
			for i, name := range []string{"edge-01", "edge-02"} {
				a, err := h.st.Agents().Create(context.Background(), store.NewAgent{Name: name, URL: "http://" + name + ".example.test:5000"})
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					h.agentA = a.ID
				} else {
					h.agentB = a.ID
				}
			}
			fn(t, h)
		})
	}
}

func openHistoryStore(t *testing.T, engine string, clock *storetest.Clock) store.Store {
	dir := t.TempDir()
	var s store.Store
	var err error
	if engine == "sqlite" {
		s, err = sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: historyInstall, Now: clock.Now})
	} else {
		s, err = postgres.Open(context.Background(), postgres.Options{URL: pgtest.DSN(t), Schema: pgtest.Schema(t), Dir: dir,
			InstallID: historyInstall, MaxConns: 8, StartupTimeout: 30 * time.Second, Now: clock.Now})
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// historySecret stands in for a webhook secret; history never shows it.
const historySecret = "SyntheticHistorySecret0123456789"

// dest creates a destination; webhooks are settled by the test, other
// types are never claimed, so their items stay pending.
func (h *hx) dest(name, typ string, enabled bool) string {
	h.t.Helper()
	d, err := h.st.Destinations().Create(context.Background(), store.DestinationInput{Name: name, Type: typ,
		URL: "https://hooks.example.test/" + name + "/" + historySecret, Enabled: enabled, Target: "https://hooks.example.test/…/****"})
	if err != nil {
		h.t.Fatal(err)
	}
	return d.ID
}

func (h *hx) rule(name, agent string, dests ...string) store.Rule {
	h.t.Helper()
	th := 5.0
	in, err := store.NormalizeRule(store.RuleInput{Name: name, Enabled: true, AgentID: agent, DestinationIDs: dests,
		TriggerType: store.TriggerThreshold,
		Parameters:  []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: &th}}})
	if err != nil {
		h.t.Fatal(err)
	}
	r, err := h.st.AlertRules().Create(context.Background(), in)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// raise commits a breach of r on agent at the clock's time, as the
// scheduler does with the outbox dispatcher, and returns the event.
func (h *hx) raise(r store.Rule, agent string) store.AlertEvent {
	h.t.Helper()
	end := h.clock.Now().Truncate(time.Minute)
	v, th := 20.0, 5.0
	body, _ := json.Marshal(alerts.Payload{RuleID: r.ID, RuleName: r.Name, TriggerType: r.TriggerType, AgentID: agent,
		WindowStart: end.Add(-5 * time.Minute), WindowEnd: end, Complete: true, HasData: true,
		Measures: []alerts.Measure{{Parameter: "error_rate", Value: &v, Threshold: &th}}})
	ev := store.AlertEvent{ID: store.NewID("evt_"), RuleID: r.ID, RuleName: r.Name, AgentID: agent, Kind: r.TriggerType,
		WindowStart: end.Add(-5 * time.Minute), WindowEnd: end, Complete: true, Payload: string(body)}
	key := r.ID + "/" + agent
	commit := store.AlertCommit{State: store.AlertState{RuleID: r.ID, AgentID: agent, Status: store.AlertBreached,
		Since: end, WindowEnd: end, FiredWindowEnd: end}, Prev: h.prev[key], EvaluatedAt: h.clock.Now(), Triggered: true}
	if err := h.st.AlertStates().Commit(context.Background(), commit, func(tx store.AlertTx) error {
		return delivery.Outbox{}.Enqueue(context.Background(), tx, ev)
	}); err != nil {
		h.t.Fatal(err)
	}
	h.prev[key] = end
	return ev
}

// later moves the clock on by d.
func (h *hx) later(d time.Duration) { h.clock.Set(h.clock.Now().Add(d)) }

// settle sends the waiting webhook items whose event and destination want
// names, ending each in the state named there (succeeded,
// failed_permanent, failed_retryable or uncertain), as a worker would.
// An item named with "in_flight" is claimed and its send begun, never
// finished.
func (h *hx) settle(want map[[2]string]string) {
	h.t.Helper()
	ctx := context.Background()
	for range 50 {
		claimed, err := h.st.Outbox().Claim(ctx, store.OutboxClaim{Owner: "test", Now: h.clock.Now(), Lease: time.Hour,
			Limit: 50, Types: []string{store.DestinationWebhook}})
		if err != nil {
			h.t.Fatal(err)
		}
		progressed := false
		for _, c := range claimed {
			state, ok := want[[2]string{c.Item.EventID, c.Item.DestinationID}]
			if !ok {
				continue
			}
			delete(want, [2]string{c.Item.EventID, c.Item.DestinationID})
			progressed = true
			n, err := h.st.Outbox().Begin(ctx, c.Item.ID, "test", h.clock.Now())
			if err != nil {
				h.t.Fatal(err)
			}
			if state == store.OutboxInFlight {
				continue
			}
			outcome, class := map[string][2]string{
				store.OutboxSucceeded: {store.AttemptSuccess, "2xx"},
				store.OutboxPermanent: {store.AttemptPermanent, "4xx"},
				store.OutboxRetryable: {store.AttemptRetryable, "5xx"},
				store.OutboxUncertain: {store.AttemptUncertain, "timeout"},
			}[state][0], map[string]string{
				store.OutboxSucceeded: "2xx", store.OutboxPermanent: "4xx", store.OutboxRetryable: "5xx", store.OutboxUncertain: "timeout",
			}[state]
			if err := h.st.Outbox().Finish(ctx, store.OutboxFinish{ID: c.Item.ID, Owner: "test", State: state,
				NextAttemptAt: h.clock.Now().Add(time.Hour),
				Attempt: store.DeliveryAttempt{ItemID: c.Item.ID, Attempt: n, StartedAt: h.clock.Now(), FinishedAt: h.clock.Now(),
					Outcome: outcome, StatusClass: class, Error: "receiver answered " + class}}); err != nil {
				h.t.Fatal(err)
			}
		}
		if _, err := h.st.Outbox().Release(ctx, "test", h.clock.Now()); err != nil {
			h.t.Fatal(err)
		}
		if !progressed || len(want) == 0 {
			break
		}
	}
	if len(want) > 0 {
		h.t.Fatalf("items never claimed: %v", want)
	}
}

func (h *hx) list(q store.AlertHistoryQuery) []store.AlertHistoryEntry {
	h.t.Helper()
	if q.To.IsZero() {
		q.To = h.clock.Now().Add(time.Second)
	}
	out, err := h.st.AlertHistory().List(context.Background(), q)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func ids(entries []store.AlertHistoryEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Event.ID
	}
	return out
}

// fixture raises five alerts, one of each history status:
//
//	delivered  rule one on A, webhook w1 succeeded
//	failed     rule one on A, w1 failed for good
//	pending    rule two on B, w2 succeeded, Discord d1 still waiting
//	uncertain  rule one on A, w1 cut off mid-send
//	skipped    rule three on B, its only destination disabled
type fixture struct {
	one, two, three                           store.Rule
	w1, w2, d1                                string
	delivered, failed, pending, uncertain, sk store.AlertEvent
	// at is each event's creation time, the clock when it was raised.
	at map[string]time.Time
}

func (h *hx) fixture() fixture {
	f := fixture{at: map[string]time.Time{}}
	f.w1, f.w2 = h.dest("w1", store.DestinationWebhook, true), h.dest("w2", store.DestinationWebhook, true)
	f.d1 = h.dest("d1", store.DestinationDiscord, true)
	off := h.dest("off", store.DestinationWebhook, false)
	f.one, f.two, f.three = h.rule("rule one", h.agentA, f.w1), h.rule("rule two", h.agentB, f.w2, f.d1), h.rule("rule three", h.agentB, off)
	f.delivered = h.raise(f.one, h.agentA)
	f.at[f.delivered.ID] = h.clock.Now()
	h.later(5 * time.Minute)
	f.failed = h.raise(f.one, h.agentA)
	f.at[f.failed.ID] = h.clock.Now()
	h.later(5 * time.Minute)
	f.pending = h.raise(f.two, h.agentB)
	f.at[f.pending.ID] = h.clock.Now()
	h.later(5 * time.Minute)
	f.uncertain = h.raise(f.one, h.agentA)
	f.at[f.uncertain.ID] = h.clock.Now()
	h.later(5 * time.Minute)
	f.sk = h.raise(f.three, h.agentB)
	f.at[f.sk.ID] = h.clock.Now()
	h.later(time.Minute)
	h.settle(map[[2]string]string{
		{f.delivered.ID, f.w1}: store.OutboxSucceeded,
		{f.failed.ID, f.w1}:    store.OutboxPermanent,
		{f.pending.ID, f.w2}:   store.OutboxSucceeded,
		{f.uncertain.ID, f.w1}: store.OutboxUncertain,
	})
	return f
}

// TestHistoryCursorPagination: pages follow each other newest first by
// creation time, then ID, with no entry lost or repeated, also when two
// events share a creation time.
func TestHistoryCursorPagination(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		w := h.dest("w", store.DestinationWebhook, true)
		rA, rB := h.rule("on a", h.agentA, w), h.rule("on b", h.agentB, w)
		var want []store.AlertEvent
		for i := range 7 {
			r, agent := rA, h.agentA
			if i%2 == 1 {
				r, agent = rB, h.agentB
			}
			want = append(want, h.raise(r, agent))
			if i != 2 { // events 2 and 3 share a creation time
				h.later(time.Minute)
			}
		}
		all := h.list(store.AlertHistoryQuery{Limit: 500})
		if len(all) != 7 {
			t.Fatalf("%d entries, want 7", len(all))
		}
		for i := 1; i < len(all); i++ {
			a, b := all[i-1].Event, all[i].Event
			if a.CreatedAt.Before(b.CreatedAt) || (a.CreatedAt.Equal(b.CreatedAt) && a.ID < b.ID) {
				t.Fatalf("entry %d (%s %s) before entry %d (%s %s) is not newer", i-1, a.CreatedAt, a.ID, i, b.CreatedAt, b.ID)
			}
		}
		var paged []string
		var after *store.HistoryCursor
		for pages := 0; ; pages++ {
			if pages > 5 {
				t.Fatal("paging does not end")
			}
			page := h.list(store.AlertHistoryQuery{Limit: 3, After: after})
			paged = append(paged, ids(page)...)
			if len(page) < 3 {
				break
			}
			last := page[len(page)-1].Event
			after = &store.HistoryCursor{CreatedAt: last.CreatedAt, ID: last.ID}
		}
		if !slices.Equal(paged, ids(all)) {
			t.Fatalf("paged %v, want %v", paged, ids(all))
		}
		for _, e := range want {
			if !slices.Contains(paged, e.ID) {
				t.Fatalf("event %s missing", e.ID)
			}
		}
		if _, err := h.st.AlertHistory().List(context.Background(), store.AlertHistoryQuery{Limit: 502}); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("limit over the cap = %v", err)
		}
	})
}

// TestHistoryFilters: rule (also a deleted one's ID), agent, destination
// type, status and interval each narrow the list.
func TestHistoryFilters(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		f := h.fixture()
		statuses := map[string]string{}
		for _, e := range h.list(store.AlertHistoryQuery{}) {
			statuses[e.Event.ID] = e.Status
		}
		for id, want := range map[string]string{f.delivered.ID: store.HistoryDelivered, f.failed.ID: store.HistoryFailed,
			f.pending.ID: store.HistoryPending, f.uncertain.ID: store.HistoryUncertain, f.sk.ID: store.HistorySkipped} {
			if statuses[id] != want {
				t.Errorf("event %s status %q, want %q", id, statuses[id], want)
			}
		}
		for name, c := range map[string]struct {
			q    store.AlertHistoryQuery
			want []string
		}{
			"rule":        {store.AlertHistoryQuery{RuleID: f.one.ID}, []string{f.uncertain.ID, f.failed.ID, f.delivered.ID}},
			"agent":       {store.AlertHistoryQuery{AgentIDs: []string{h.agentB}}, []string{f.sk.ID, f.pending.ID}},
			"no agent":    {store.AlertHistoryQuery{AgentIDs: []string{}}, nil},
			"discord":     {store.AlertHistoryQuery{DestinationType: store.DestinationDiscord}, []string{f.pending.ID}},
			"telegram":    {store.AlertHistoryQuery{DestinationType: store.DestinationTelegram}, nil},
			"delivered":   {store.AlertHistoryQuery{Status: store.HistoryDelivered}, []string{f.delivered.ID}},
			"failed":      {store.AlertHistoryQuery{Status: store.HistoryFailed}, []string{f.failed.ID}},
			"pending":     {store.AlertHistoryQuery{Status: store.HistoryPending}, []string{f.pending.ID}},
			"uncertain":   {store.AlertHistoryQuery{Status: store.HistoryUncertain}, []string{f.uncertain.ID}},
			"skipped":     {store.AlertHistoryQuery{Status: store.HistorySkipped}, []string{f.sk.ID}},
			"rule+status": {store.AlertHistoryQuery{RuleID: f.one.ID, Status: store.HistoryFailed}, []string{f.failed.ID}},
			"interval": {store.AlertHistoryQuery{From: f.at[f.failed.ID], To: f.at[f.uncertain.ID]},
				[]string{f.pending.ID, f.failed.ID}},
		} {
			if got := ids(h.list(c.q)); !slices.Equal(got, c.want) {
				t.Errorf("%s: %v, want %v", name, got, c.want)
			}
		}
		// Deliveries come in the rule's order, with their destinations.
		for _, e := range h.list(store.AlertHistoryQuery{RuleID: f.two.ID}) {
			if len(e.Deliveries) != 2 || e.Deliveries[0].DestinationID != f.w2 || e.Deliveries[1].DestinationID != f.d1 ||
				e.Deliveries[1].DestinationType != store.DestinationDiscord || e.Deliveries[1].DestinationName != "d1" ||
				alerts.DeliveryStatus(e.Deliveries[0]) != alerts.DeliveryDelivered || alerts.DeliveryStatus(e.Deliveries[1]) != alerts.DeliveryPending {
				t.Fatalf("deliveries %+v", e.Deliveries)
			}
		}
		for _, e := range h.list(store.AlertHistoryQuery{Status: store.HistoryFailed}) {
			if d := e.Deliveries[0]; d.Attempts != 1 || alerts.ErrorClass(d) != "4xx" {
				t.Fatalf("failed delivery %+v", d)
			}
		}
	})
}

// TestStatsParity: v3's total, success, failed and last 24 hours, with
// v4's pending, uncertain and skipped; the alert counts add up to the
// total, and the delivery counts count one row per alert and
// destination, as v3's history did.
func TestStatsParity(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		f := h.fixture()
		from := historyDay
		st, err := h.st.AlertHistory().Stats(context.Background(), store.AlertHistoryStatsQuery{From: from,
			To: h.clock.Now(), Since: h.clock.Now().Add(-24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		want := store.AlertHistoryStats{Total: 5, Delivered: 1, Failed: 1, Pending: 1, Uncertain: 1, Skipped: 1, Last24h: 5,
			Deliveries: store.DeliveryCounts{Total: 5, Delivered: 2, Failed: 1, Uncertain: 1, Pending: 1}}
		if st != want {
			t.Fatalf("stats %+v, want %+v", st, want)
		}
		if st.Delivered+st.Failed+st.Pending+st.Uncertain+st.Skipped != st.Total {
			t.Fatalf("counts don't add up: %+v", st)
		}
		// Two days later one more alert: last24h counts only it, and the
		// interval still counts all six.
		h.later(48 * time.Hour)
		h.raise(f.one, h.agentA)
		h.later(time.Minute)
		st, err = h.st.AlertHistory().Stats(context.Background(), store.AlertHistoryStatsQuery{From: from,
			To: h.clock.Now(), Since: h.clock.Now().Add(-24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if st.Total != 6 || st.Last24h != 1 || st.Pending != 2 || st.Deliveries.Total != 6 {
			t.Fatalf("stats two days later %+v", st)
		}
		// An interval of the last day alone still counts last24h.
		st, err = h.st.AlertHistory().Stats(context.Background(), store.AlertHistoryStatsQuery{From: h.clock.Now().Add(-time.Hour),
			To: h.clock.Now(), Since: h.clock.Now().Add(-24 * time.Hour)})
		if err != nil || st.Total != 1 || st.Last24h != 1 {
			t.Fatalf("last hour %+v %v", st, err)
		}
	})
}

// TestStatsScopedToAllowedAgents: statistics and the list count only the
// agents asked for, and nothing for an empty agent list.
func TestStatsScopedToAllowedAgents(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		h.fixture()
		q := store.AlertHistoryStatsQuery{From: historyDay, To: h.clock.Now(), Since: h.clock.Now().Add(-24 * time.Hour)}
		q.AgentIDs = []string{h.agentA}
		st, err := h.st.AlertHistory().Stats(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		if st.Total != 3 || st.Pending != 0 || st.Skipped != 0 || st.Last24h != 3 || st.Deliveries.Total != 3 {
			t.Fatalf("agent A stats %+v", st)
		}
		q.AgentIDs = []string{h.agentB}
		if st, err = h.st.AlertHistory().Stats(context.Background(), q); err != nil || st.Total != 2 || st.Pending != 1 ||
			st.Skipped != 1 || st.Deliveries.Total != 2 {
			t.Fatalf("agent B stats %+v %v", st, err)
		}
		q.AgentIDs = []string{}
		if st, err = h.st.AlertHistory().Stats(context.Background(), q); err != nil || st != (store.AlertHistoryStats{}) {
			t.Fatalf("no agent %+v %v", st, err)
		}
		for _, e := range h.list(store.AlertHistoryQuery{AgentIDs: []string{h.agentA}}) {
			if e.Event.AgentID != h.agentA {
				t.Fatalf("agent A's list holds %s", e.Event.AgentID)
			}
		}
	})
}

// TestHistoryReadableAfterRuleDelete: a deleted rule's alerts keep its
// name, are still found by its ID, and its waiting deliveries are
// cancelled, so the alert shows as skipped.
func TestHistoryReadableAfterRuleDelete(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		ctx := context.Background()
		w := h.dest("w", store.DestinationWebhook, true)
		r := h.rule("short-lived rule", h.agentA, w)
		ev := h.raise(r, h.agentA)
		h.later(time.Minute)
		if err := h.st.AlertRules().Delete(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.Outbox().Sweep(ctx, h.clock.Now(), 0); err != nil {
			t.Fatal(err)
		}
		got := h.list(store.AlertHistoryQuery{RuleID: r.ID})
		if len(got) != 1 {
			t.Fatalf("%d entries for the deleted rule, want 1", len(got))
		}
		e := got[0]
		if e.Event.ID != ev.ID || e.Event.RuleID != "" || e.OriginRuleID != r.ID || e.Event.RuleName != "short-lived rule" ||
			e.Status != store.HistorySkipped || len(e.Deliveries) != 1 ||
			alerts.DeliveryStatus(e.Deliveries[0]) != alerts.DeliveryCancelled || alerts.ErrorClass(e.Deliveries[0]) != "cancelled" {
			t.Fatalf("entry %+v", e)
		}
		if m := alerts.Message(e.Event); m != "error_rate 20.00% (threshold 5.00%)" {
			t.Fatalf("message %q", m)
		}
	})
}

// TestPendingNeverPruned: a prune past every alert's age deletes only
// alerts whose deliveries ended; one still pending, retrying or in flight
// stays, with its items.
func TestPendingNeverPruned(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		ctx := context.Background()
		w, wr, wf := h.dest("w", store.DestinationWebhook, true), h.dest("wr", store.DestinationWebhook, true), h.dest("wf", store.DestinationWebhook, true)
		d := h.dest("d", store.DestinationDiscord, true)
		rDone, rWait := h.rule("done", h.agentA, w), h.rule("waits", h.agentB, d)
		rRetry, rFlight := h.rule("retries", h.agentA, wr), h.rule("in flight", h.agentB, wf)
		done := h.raise(rDone, h.agentA)
		h.later(time.Minute)
		wait := h.raise(rWait, h.agentB)
		retry := h.raise(rRetry, h.agentA)
		flight := h.raise(rFlight, h.agentB)
		h.later(time.Minute)
		h.settle(map[[2]string]string{{done.ID, w}: store.OutboxSucceeded, {retry.ID, wr}: store.OutboxRetryable,
			{flight.ID, wf}: store.OutboxInFlight})
		h.later(200 * 24 * time.Hour)
		n, err := h.st.AlertHistory().Prune(ctx, h.clock.Now(), 100)
		if err != nil || n != 1 {
			t.Fatalf("prune = %d %v, want 1", n, err)
		}
		left := ids(h.list(store.AlertHistoryQuery{}))
		slices.Sort(left)
		want := []string{wait.ID, retry.ID, flight.ID}
		slices.Sort(want)
		if !slices.Equal(left, want) {
			t.Fatalf("left %v, want %v", left, want)
		}
		items, err := h.st.Outbox().List(ctx, store.OutboxQuery{EventID: done.ID})
		if err != nil || len(items) != 0 {
			t.Fatalf("pruned alert's items = %v %v", items, err)
		}
		if items, err = h.st.Outbox().List(ctx, store.OutboxQuery{EventID: retry.ID}); err != nil || len(items) != 1 {
			t.Fatalf("waiting alert's items = %v %v", items, err)
		}
		if as, err := h.st.Outbox().Attempts(ctx, items[0].ID); err != nil || len(as) != 1 {
			t.Fatalf("waiting alert's attempts = %v %v", as, err)
		}
	})
}

// TestHistoryRetentionPrunes: v3 never pruned its history. The summary
// pruner now also deletes alerts older than the alert history retention,
// in batches, and keeps newer ones; a second cycle deletes nothing more.
func TestHistoryRetentionPrunes(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		ctx := context.Background()
		w := h.dest("w", store.DestinationWebhook, true)
		r := h.rule("old and new", h.agentA, w)
		want := map[[2]string]string{}
		for range 5 {
			ev := h.raise(r, h.agentA)
			want[[2]string{ev.ID, w}] = store.OutboxSucceeded
			h.later(time.Minute)
		}
		h.settle(want)
		h.later(40 * 24 * time.Hour)
		recent := h.raise(r, h.agentA)
		h.later(5 * 24 * time.Hour)
		var batches []int
		p := &analytics.Pruner{Store: h.st.Summaries(), History: h.st.AlertHistory(), Now: h.clock.Now,
			BatchRows: 2, Pause: time.Millisecond,
			Retention: func(context.Context) (analytics.Retention, error) {
				r := analytics.DefaultRetention
				r.AlertHistory = 30 * analytics.Day
				return r, nil
			},
			AfterBatch: func(target store.PruneTarget, _ string, n int) {
				if target == analytics.PruneAlertHistory {
					batches = append(batches, n)
				}
			}}
		rep, err := p.Cycle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Deleted[analytics.PruneAlertHistory] != 5 || !slices.Equal(batches, []int{2, 2, 1}) {
			t.Fatalf("pruned %d in batches %v, want 5 in 2, 2, 1", rep.Deleted[analytics.PruneAlertHistory], batches)
		}
		if left := ids(h.list(store.AlertHistoryQuery{})); !slices.Equal(left, []string{recent.ID}) {
			t.Fatalf("left %v, want only the recent alert", left)
		}
		if rep, err = p.Cycle(ctx); err != nil || rep.Deleted[analytics.PruneAlertHistory] != 0 {
			t.Fatalf("second cycle %v %v", rep.Deleted, err)
		}
	})
}

// TestHistoryNoSecretsInStore: what history reads of a delivery holds no
// destination URL or secret, only the redacted target.
func TestHistoryNoSecretsInStore(t *testing.T) {
	eachEngine(t, func(t *testing.T, h *hx) {
		h.fixture()
		for _, e := range h.list(store.AlertHistoryQuery{}) {
			for _, d := range e.Deliveries {
				if strings.Contains(d.Target+d.LastError+d.DestinationName, historySecret) {
					t.Fatalf("delivery shows the secret: %+v", d)
				}
			}
		}
	})
}

func TestMessageAndStatus(t *testing.T) {
	v, th, rt := 12.345, 10.0, 812.4
	body, _ := json.Marshal(alerts.Payload{Measures: []alerts.Measure{
		{Parameter: "error_rate", Value: &v, Threshold: &th},
		{Parameter: "response_time", Value: &rt},
		{Parameter: "top_hosts", Items: []alerts.Item{{Key: "a.example.test", Count: 3}, {Key: "b.example.test", Count: 1}}},
		{Parameter: "top_ips", Unavailable: alerts.ClientIPsNotStored},
	}})
	m := alerts.Message(store.AlertEvent{Payload: string(body)})
	if m != "error_rate 12.35% (threshold 10.00%); response_time 812 ms; top_hosts 2 entries; top_ips unavailable (client_ips_not_stored); the window had missing data" {
		t.Fatalf("message %q", m)
	}
	if strings.Contains(m, "example.test") {
		t.Fatal("the message lists entries")
	}
	if m := alerts.Message(store.AlertEvent{Payload: "{}", Complete: true}); m != "Nothing measured." {
		t.Fatalf("empty message %q", m)
	}
	for _, c := range []struct {
		d            store.HistoryDelivery
		status, errc string
	}{
		{store.HistoryDelivery{State: store.OutboxPending}, alerts.DeliveryPending, ""},
		{store.HistoryDelivery{State: store.OutboxInFlight, Attempts: 1}, alerts.DeliveryPending, ""},
		{store.HistoryDelivery{State: store.OutboxInFlight, Attempts: 2, LastOutcome: store.AttemptRetryable, LastStatusClass: "5xx"}, alerts.DeliveryRetrying, "5xx"},
		{store.HistoryDelivery{State: store.OutboxRetryable, Attempts: 1, LastOutcome: store.AttemptRetryable, LastStatusClass: "network"}, alerts.DeliveryRetrying, "network"},
		{store.HistoryDelivery{State: store.OutboxSucceeded, Attempts: 2, LastOutcome: store.AttemptSuccess, LastStatusClass: "2xx"}, alerts.DeliveryDelivered, ""},
		{store.HistoryDelivery{State: store.OutboxPermanent, LastError: "expired before delivery"}, alerts.DeliveryFailed, "expired"},
		{store.HistoryDelivery{State: store.OutboxUncertain, LastOutcome: store.AttemptUncertain, LastStatusClass: "none"}, alerts.DeliveryUncertain, "uncertain"},
		{store.HistoryDelivery{State: store.OutboxCancelled}, alerts.DeliveryCancelled, "cancelled"},
	} {
		if s, e := alerts.DeliveryStatus(c.d), alerts.ErrorClass(c.d); s != c.status || e != c.errc {
			t.Errorf("%+v: %s %q, want %s %q", c.d, s, e, c.status, c.errc)
		}
	}
}

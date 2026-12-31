package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// historySecret stands in for a webhook secret and payloadMarker for the
// notification body; neither may reach a history answer.
const (
	historySecret = "SyntheticHistoryToken0123456789abcdef"
	payloadMarker = "synthetic-payload-body"
)

// historySite is an alert site with one rule on each agent, each with a
// webhook holding a secret, and alerts raised on both.
type historySite struct {
	*site
	admin          []*http.Cookie
	agentA, agentB string
	ruleA, ruleB   store.Rule
	dest           string
	prev           map[string]time.Time
	at             time.Time
}

func newHistorySite(t *testing.T) *historySite {
	t.Helper()
	x, admin, agentA, agentB, _ := alertSite(t)
	h := &historySite{site: x, admin: admin, agentA: agentA, agentB: agentB, prev: map[string]time.Time{},
		at: time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)}
	ctx := context.Background()
	d, err := x.store.Destinations().Create(ctx, store.DestinationInput{Name: "ops hook", Type: store.DestinationWebhook,
		URL: "https://hooks.example.test/notify/" + historySecret, Target: "https://hooks.example.test/…/****", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	h.dest = d.ID
	for i, agent := range []string{agentA, agentB} {
		th := 5.0
		in, err := store.NormalizeRule(store.RuleInput{Name: "errors on " + agent, Enabled: true, AgentID: agent,
			DestinationIDs: []string{d.ID}, TriggerType: store.TriggerThreshold,
			Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: &th}}})
		if err != nil {
			t.Fatal(err)
		}
		r, err := x.store.AlertRules().Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			h.ruleA = r
		} else {
			h.ruleB = r
		}
	}
	return h
}

// raise commits an alert of r as the scheduler does, a minute after the
// last one.
func (h *historySite) raise(t *testing.T, r store.Rule) string {
	t.Helper()
	h.at = h.at.Add(time.Minute)
	ev := store.AlertEvent{ID: store.NewID("evt_"), RuleID: r.ID, RuleName: r.Name, AgentID: r.AgentID, Kind: r.TriggerType,
		WindowStart: h.at.Add(-5 * time.Minute), WindowEnd: h.at, Complete: true,
		Payload: `{"measures":[{"parameter":"error_rate","value":20,"threshold":5}],"note":"` + payloadMarker + `"}`}
	commit := store.AlertCommit{State: store.AlertState{RuleID: r.ID, AgentID: r.AgentID, Status: store.AlertBreached,
		Since: h.at, WindowEnd: h.at, FiredWindowEnd: h.at}, Prev: h.prev[r.ID], EvaluatedAt: h.at, Triggered: true}
	if err := h.store.AlertStates().Commit(context.Background(), commit, func(tx store.AlertTx) error {
		return delivery.Outbox{}.Enqueue(context.Background(), tx, ev)
	}); err != nil {
		t.Fatal(err)
	}
	h.prev[r.ID] = h.at
	// Creation times follow the wall clock; keep them distinct.
	time.Sleep(2 * time.Millisecond)
	return ev.ID
}

func historyPage(t *testing.T, b []byte) gen.AlertHistoryPage {
	t.Helper()
	var p gen.AlertHistoryPage
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func historyStats(t *testing.T, b []byte) gen.AlertHistoryStats {
	t.Helper()
	var s gen.AlertHistoryStats
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestHistoryFilteredByAgentGrant: a viewer granted agent A sees none of
// agent B's alerts, in the list or in the counts, and naming agent B is
// refused; an administrator sees both.
func TestHistoryFilteredByAgentGrant(t *testing.T) {
	h := newHistorySite(t)
	for range 2 {
		h.raise(t, h.ruleA)
	}
	for range 3 {
		h.raise(t, h.ruleB)
	}
	viewer := h.createLimitedUser(t, h.admin, "viewer-history", []string{h.agentA}, nil)

	w := h.expect(t, http.MethodGet, "/api/v1/alerts/history", nil, viewer, http.StatusOK)
	page := historyPage(t, w.Body.Bytes())
	if len(page.Items) != 2 {
		t.Fatalf("viewer sees %d alerts, want 2: %s", len(page.Items), w.Body)
	}
	for _, it := range page.Items {
		if it.AgentId.MustGet() != h.agentA {
			t.Fatalf("viewer sees agent %s's alert", it.AgentId.MustGet())
		}
	}
	w = h.expect(t, http.MethodGet, "/api/v1/alerts/history/stats", nil, viewer, http.StatusOK)
	if st := historyStats(t, w.Body.Bytes()); st.Total != 2 || st.Pending != 2 || st.Last24h != 2 || st.Deliveries.Total != 2 {
		t.Fatalf("viewer stats %s, want 2 alerts", w.Body)
	}
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?agentId="+h.agentB, nil, viewer, http.StatusForbidden)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history/stats?agentId="+h.agentB, nil, viewer, http.StatusForbidden)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?agentId="+h.agentA+"&agentId="+h.agentB, nil, viewer, http.StatusForbidden)

	w = h.expect(t, http.MethodGet, "/api/v1/alerts/history/stats", nil, h.admin, http.StatusOK)
	if st := historyStats(t, w.Body.Bytes()); st.Total != 5 {
		t.Fatalf("admin stats %s, want 5 alerts", w.Body)
	}
	w = h.expect(t, http.MethodGet, "/api/v1/alerts/history?agentId="+h.agentB, nil, h.admin, http.StatusOK)
	if p := historyPage(t, w.Body.Bytes()); len(p.Items) != 3 {
		t.Fatalf("admin's agent B list has %d alerts, want 3", len(p.Items))
	}

	// A viewer who sees no agent gets 403, never an empty page.
	none := h.createLimitedUser(t, h.admin, "viewer-none", []string{}, nil)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history", nil, none, http.StatusForbidden)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history", nil, nil, http.StatusUnauthorized)
}

// TestHistoryAPIPagingAndFilters: pages follow each other through the
// cursor, a cursor is refused for other filters, the limit is capped at
// 500, and the filters reach the store.
func TestHistoryAPIPagingAndFilters(t *testing.T) {
	h := newHistorySite(t)
	var want []string
	for i := range 5 {
		r := h.ruleA
		if i%2 == 1 {
			r = h.ruleB
		}
		want = append([]string{h.raise(t, r)}, want...)
	}
	var got []string
	path := "/api/v1/alerts/history?limit=2"
	for pages := 0; ; pages++ {
		if pages > 4 {
			t.Fatal("paging does not end")
		}
		w := h.expect(t, http.MethodGet, path, nil, h.admin, http.StatusOK)
		p := historyPage(t, w.Body.Bytes())
		for _, it := range p.Items {
			got = append(got, it.Id)
		}
		if p.NextCursor.IsNull() {
			break
		}
		path = "/api/v1/alerts/history?limit=2&cursor=" + url.QueryEscape(p.NextCursor.MustGet())
		if pages == 0 {
			// The same cursor with another filter is refused.
			w := h.expect(t, http.MethodGet, path+"&ruleId="+h.ruleA.ID, nil, h.admin, http.StatusBadRequest)
			if !strings.Contains(w.Body.String(), "cursor_invalid") {
				t.Fatalf("cursor with other filters = %s", w.Body)
			}
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("paged %v, want %v", got, want)
	}
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?limit=501", nil, h.admin, http.StatusBadRequest)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?limit=500", nil, h.admin, http.StatusOK)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?status=lost", nil, h.admin, http.StatusBadRequest)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?destinationType=pager", nil, h.admin, http.StatusBadRequest)
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?cursor=h1.bm90LWpzb24", nil, h.admin, http.StatusBadRequest)
	from := time.Now().UTC().Add(time.Hour).Format("2006-01-02T15:04:05.000Z")
	h.expect(t, http.MethodGet, "/api/v1/alerts/history?from="+from, nil, h.admin, http.StatusBadRequest)

	for q, n := range map[string]int{
		"ruleId=" + h.ruleA.ID:    3,
		"ruleId=" + h.ruleB.ID:    2,
		"status=pending":          5,
		"status=delivered":        0,
		"destinationType=webhook": 5,
		"destinationType=discord": 0,
	} {
		w := h.expect(t, http.MethodGet, "/api/v1/alerts/history?"+q, nil, h.admin, http.StatusOK)
		if p := historyPage(t, w.Body.Bytes()); len(p.Items) != n {
			t.Errorf("%s: %d alerts, want %d", q, len(p.Items), n)
		}
	}
}

// TestHistoryNoSecrets: no destination URL, token or notification body
// reaches a history answer; the delivery shows only the redacted target
// and an error class.
func TestHistoryNoSecrets(t *testing.T) {
	h := newHistorySite(t)
	h.raise(t, h.ruleA)
	ctx := context.Background()
	claimed, err := h.store.Outbox().Claim(ctx, store.OutboxClaim{Owner: "test", Now: time.Now(), Lease: time.Hour, Limit: 10,
		Types: []string{store.DestinationWebhook}})
	if err != nil || len(claimed) == 0 {
		t.Fatalf("claim %v %v", claimed, err)
	}
	for _, c := range claimed {
		n, err := h.store.Outbox().Begin(ctx, c.Item.ID, "test", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := h.store.Outbox().Finish(ctx, store.OutboxFinish{ID: c.Item.ID, Owner: "test", State: store.OutboxPermanent,
			Attempt: store.DeliveryAttempt{ItemID: c.Item.ID, Attempt: n, StartedAt: time.Now(), FinishedAt: time.Now(),
				Outcome: store.AttemptPermanent, StatusClass: "4xx", Error: "receiver answered 404"}}); err != nil {
			t.Fatal(err)
		}
	}
	w := h.expect(t, http.MethodGet, "/api/v1/alerts/history", nil, h.admin, http.StatusOK)
	body := w.Body.String()
	for _, secret := range []string{historySecret, "/notify/", payloadMarker, "receiver answered", "https://hooks.example.test/notify"} {
		if strings.Contains(body, secret) {
			t.Fatalf("history answer holds %q: %s", secret, body)
		}
	}
	p := historyPage(t, w.Body.Bytes())
	it := p.Items[0]
	d := it.Deliveries[0]
	if it.DeliveryStatus != "failed" || d.Status != "failed" || d.LastErrorClass.MustGet() != "4xx" || d.Attempts != 1 ||
		d.Target.MustGet() != "https://hooks.example.test/…/****" || d.DestinationName.MustGet() != "ops hook" ||
		it.Message != "error_rate 20.00% (threshold 5.00%)" {
		t.Fatalf("entry %s", body)
	}
}

// TestHistoryReadOnlyToken: an API token scoped to alerts:read, as a
// mobile client holds, reads history and statistics with the same
// handlers and may not change rules.
func TestHistoryReadOnlyToken(t *testing.T) {
	h := newHistorySite(t)
	h.raise(t, h.ruleA)
	tok := h.createToken(t, h.admin, map[string]any{"name": "synthetic-mobile", "scopes": []string{"alerts:read"}})
	if w := h.withToken(t, http.MethodGet, "/api/v1/alerts/history", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusOK ||
		len(historyPage(t, w.Body.Bytes()).Items) != 1 {
		t.Fatalf("token history = %d %s", w.Code, w.Body)
	}
	if w := h.withToken(t, http.MethodGet, "/api/v1/alerts/history/stats", "X-TLD-Token", tok.Token, nil); w.Code != http.StatusOK {
		t.Fatalf("token stats = %d %s", w.Code, w.Body)
	}
	if w := h.withToken(t, http.MethodDelete, "/api/v1/alerts/rules/"+h.ruleA.ID, "X-TLD-Token", tok.Token, nil); w.Code != http.StatusForbidden {
		t.Fatalf("token delete = %d, want 403", w.Code)
	}
}

// TestAlertHistoryRetentionSetting: the retention settings carry the
// alert history retention, 90 days by default, outside the summary
// levels' order, within 1 to 3,650 days.
func TestAlertHistoryRetentionSetting(t *testing.T) {
	const day = int64(24 * time.Hour / time.Millisecond)
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	if code, got := retentionOf(t, x, admin); code != http.StatusOK || got.AlertHistoryRetentionMs != 90*day {
		t.Fatalf("default = %d %+v, want 90 days", code, got)
	}
	x.expect(t, http.MethodPatch, retentionPath, map[string]any{"alertHistoryRetentionMs": 1000 * day}, admin, http.StatusOK)
	if _, got := retentionOf(t, x, admin); got.AlertHistoryRetentionMs != 1000*day || got.DayRetentionMs != 365*day {
		t.Fatalf("after patch %+v", got)
	}
	x.expect(t, http.MethodPatch, retentionPath, map[string]any{"alertHistoryRetentionMs": day / 2}, admin, http.StatusBadRequest)
	x.expect(t, http.MethodPatch, retentionPath, map[string]any{"alertHistoryRetentionMs": 3651 * day}, admin, http.StatusBadRequest)
	x.expect(t, http.MethodPatch, retentionPath, map[string]any{"minuteRetentionMs": 2 * day}, admin, http.StatusOK)
	if _, got := retentionOf(t, x, admin); got.AlertHistoryRetentionMs != 1000*day {
		t.Fatalf("another field's change reset the history retention: %+v", got)
	}
}

package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

var metricsStart = time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

// metricsSource is the dashboard's summary reader over a test store.
type metricsSource struct {
	*analytics.Service
	agents store.Agents
}

func (m metricsSource) Agents(ctx context.Context) ([]store.Agent, error) { return m.agents.List(ctx) }

// seedMetrics registers a1, a2 and a3 and ingests 10 requests for a1 and
// 7 for a2 in the 10:00 minute; a3 has none.
func seedMetrics(t *testing.T, s store.Store) httpapi.MetricsSource {
	ctx := context.Background()
	for _, id := range []string{"a1", "a2", "a3"} {
		if _, err := s.Agents().Create(ctx, store.NewAgent{ID: id, Name: id, URL: "http://" + id + ".test:5000"}); err != nil {
			t.Fatal(err)
		}
	}
	sk := &sink.Sink{Store: s.Summaries(), Now: func() time.Time { return metricsStart.Add(time.Minute) }}
	for agent, n := range map[string]int{"a1": 10, "a2": 7} {
		b := &ingest.Batch{AgentID: agent}
		for i := range n {
			rec, _ := json.Marshal(map[string]any{"format": "json", "timestamp": metricsStart.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z"),
				"downstreamStatus": 200 + i%2*300, "durationMs": 10 * (i + 1), "serviceName": "svc-" + agent, "requestPath": "/p",
				"headers": map[string]any{"request": map[string]string{"User-Agent": "curl/8.0"}}})
			b.Records = append(b.Records, ingest.Record{Offset: int64(i + 1), Record: rec})
		}
		err := s.Ingest().Commit(ctx, store.IngestBatch{AgentID: agent, Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: int64(n), Seq: int64(n)}}},
			func(ctx context.Context, tx store.Tx) error { return sk.Apply(ctx, tx, b) })
		if err != nil {
			t.Fatal(err)
		}
	}
	return metricsSource{Service: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps}, agents: s.Agents()}
}

func metricsPath(op string, agents ...string) string {
	q := url.Values{"from": {"2026-01-02T10:00:00.000Z"}, "to": {"2026-01-02T10:05:00.000Z"}}
	for _, a := range agents {
		q.Add("agentId", a)
	}
	return "/api/v1/" + op + "?" + q.Encode()
}

func traffic(t *testing.T, x *site, cookies []*http.Cookie, agents ...string) (int, gen.TrafficMetrics) {
	t.Helper()
	w := x.do(t, http.MethodGet, metricsPath("metrics/traffic", agents...), nil, cookies)
	var out gen.TrafficMetrics
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
	}
	return w.Code, out
}

func requests(t *testing.T, n interface{ Get() (int64, error) }) int64 {
	t.Helper()
	v, err := n.Get()
	if err != nil {
		t.Fatalf("requests are null: %v", err)
	}
	return v
}

// TestCombinedQueryUsesAllowedAgents: a combined read counts only the
// agents the policy allows; naming one the caller may not see refuses the
// whole request, and a caller who sees none gets 403, never zeros.
func TestCombinedQueryUsesAllowedAgents(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedMetrics})
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)

	// No agents yet: 403 with and without agentId.
	for _, agents := range [][]string{nil, {"a1"}} {
		if code, _ := traffic(t, x, viewer, agents...); code != http.StatusForbidden {
			t.Fatalf("viewer without agents, %v = %d, want 403", agents, code)
		}
	}
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})

	if code, m := traffic(t, x, admin); code != 200 || requests(t, m.Totals.Requests) != 17 {
		t.Fatalf("administrator, every agent = %d %+v, want 17", code, m.Totals)
	}
	if code, m := traffic(t, x, viewer); code != 200 || requests(t, m.Totals.Requests) != 10 {
		t.Fatalf("viewer of a1, every agent = %d, want only a1's 10", code)
	} else if m.Top.Services.Items[0].Key != "svc-a1" || len(m.Top.Services.Items) != 1 {
		t.Fatalf("viewer sees services %v", m.Top.Services.Items)
	}
	for _, agents := range [][]string{{"a2"}, {"a1", "a2"}, {"a1", "unknown-agent"}} {
		if code, _ := traffic(t, x, viewer, agents...); code != http.StatusForbidden {
			t.Errorf("viewer of a1 naming %v = %d, want 403", agents, code)
		}
	}
	w := x.do(t, http.MethodGet, metricsPath("overview", "a1"), nil, viewer)
	var ov gen.Overview
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ov) != nil || requests(t, ov.Requests.Total) != 10 || ov.Agents.Total != 1 {
		t.Fatalf("overview of a1 = %d %s", w.Code, w.Body)
	}
}

// TestMetricsMissingAndZeroDistinct: a selected agent with no summaries
// answers null totals, never zero, and every series bucket is null.
func TestMetricsMissingAndZeroDistinct(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedMetrics})
	admin := x.signIn(t, adminName, adminPassword)
	code, m := traffic(t, x, admin, "a3")
	if code != 200 || !m.Totals.Requests.IsNull() || m.Interval.Complete || len(m.Series) != 5 {
		t.Fatalf("a3 = %d %+v", code, m)
	}
	for _, b := range m.Series {
		if !b.Requests.IsNull() || !b.P95Ms.IsNull() {
			t.Fatalf("bucket %v of an agent with no input is not null", b.Start)
		}
	}
	if !m.Top.Services.OtherRequests.IsNull() || len(m.Top.Services.Items) != 0 {
		t.Fatalf("top services of a missing interval = %+v", m.Top.Services)
	}
}

// TestTrafficTotalsIndependentOfTop: totals and top lists add up whatever
// top is (#188), and client metrics name no client address.
func TestTrafficTotalsIndependentOfTop(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedMetrics})
	admin := x.signIn(t, adminName, adminPassword)
	for _, top := range []int{1, 2, 100} {
		w := x.do(t, http.MethodGet, metricsPath("metrics/traffic", "a1", "a2")+fmt.Sprintf("&top=%d&bucketMs=60000", top), nil, admin)
		var m gen.TrafficMetrics
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &m) != nil {
			t.Fatalf("top=%d: %d %s", top, w.Code, w.Body)
		}
		sum := requests(t, m.Top.Services.OtherRequests)
		for _, it := range m.Top.Services.Items {
			sum += it.Requests
		}
		if requests(t, m.Totals.Requests) != 17 || sum != 17 || len(m.Top.Services.Items) > top {
			t.Fatalf("top=%d: total %v, items+other %d, %d items", top, m.Totals.Requests, sum, len(m.Top.Services.Items))
		}
		if m.BucketMs != 60000 || len(m.Series) != 5 || requests(t, m.Series[0].Requests) != 17 {
			t.Fatalf("series = %+v", m.Series)
		}
		if p95 := requests(t, m.Series[0].P95Ms); p95 < 90 || p95 > 101 {
			t.Fatalf("p95 = %d, want about 100", p95)
		}
	}
	w := x.do(t, http.MethodGet, metricsPath("metrics/clients", "a1"), nil, admin)
	var c gen.ClientMetrics
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil {
		t.Fatalf("clients = %d %s", w.Code, w.Body)
	}
	if len(c.Top.ClientIps.Items) != 0 || requests(t, c.Top.ClientIps.OtherRequests) != 10 || !c.Totals.UniqueClients.IsNull() {
		t.Fatalf("client addresses = %+v", c.Top.ClientIps)
	}
	if c.Top.UserAgents.Items[0].Key != "curl" {
		t.Fatalf("user agents = %+v", c.Top.UserAgents)
	}
	for _, bad := range []string{"&bucketMs=1000", "&top=0", "&top=101"} {
		if w := x.do(t, http.MethodGet, metricsPath("metrics/traffic", "a1")+bad, nil, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", bad, w.Code)
		}
	}
}

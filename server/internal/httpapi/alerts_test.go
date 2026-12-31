package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// alertSite is a site serving alerts, with two agents and a destination.
func alertSite(t *testing.T) (x *site, admin []*http.Cookie, agentA, agentB, dest string) {
	t.Helper()
	x = newSite(t, siteOptions{alerts: true})
	ctx := context.Background()
	for _, name := range []string{"edge-01", "edge-02"} {
		a, err := x.store.Agents().Create(ctx, store.NewAgent{Name: name, URL: "http://" + name + ".example.test:5000"})
		if err != nil {
			t.Fatal(err)
		}
		if agentA == "" {
			agentA = a.ID
		} else {
			agentB = a.ID
		}
	}
	d, err := x.store.Destinations().Create(ctx, store.DestinationInput{Name: "synthetic", Type: store.DestinationWebhook,
		URL: "https://hooks.example.test/synthetic", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return x, x.signIn(t, adminName, adminPassword), agentA, agentB, d.ID
}

func ruleBody(agent any, dest string) map[string]any {
	return map[string]any{"name": "synthetic errors", "agentId": agent, "destinationIds": []string{dest},
		"triggerType": "threshold", "windowMinutes": 5,
		"parameters": []map[string]any{{"parameter": "error_rate", "threshold": 5}, {"parameter": "top_hosts", "limit": 3}}}
}

func decodeRule(t *testing.T, w interface{ Bytes() []byte }) gen.AlertRule {
	t.Helper()
	var r gen.AlertRule
	if err := json.Unmarshal(w.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRuleAPIPermissions: alerts:write is needed to change rules, a rule
// on an agent needs access to it, a rule over every agent needs access to
// every agent, and each caller sees only its agents' state and results.
// The retired ALERTS_API_KEY has no part in it (B4): API tokens and roles
// decide.
func TestRuleAPIPermissions(t *testing.T) {
	x, admin, agentA, agentB, dest := alertSite(t)
	w := x.do(t, http.MethodPost, "/api/v1/alerts/rules", ruleBody(agentA, dest), admin)
	if w.Code != http.StatusCreated {
		t.Fatalf("admin create = %d %s", w.Code, w.Body)
	}
	ruleA := decodeRule(t, w.Body)
	if ruleA.Match != "any" || len(ruleA.Parameters) != 2 || ruleA.Parameters[0].Threshold.MustGet() != 5 ||
		!ruleA.Interval.IsNull() || len(ruleA.State) != 0 {
		t.Fatalf("rule = %s", w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/alerts/rules", ruleBody(nil, dest), admin)
	if w.Code != http.StatusCreated {
		t.Fatalf("admin create over every agent = %d %s", w.Code, w.Body)
	}
	every := decodeRule(t, w.Body)
	if !every.AgentId.IsNull() {
		t.Fatalf("every-agent rule = %s", w.Body)
	}

	op := x.createUserRole(t, admin, "operator-a", userPassword, "operator")
	x.patchUser(t, admin, op.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{agentA}}})
	opc := x.signIn(t, "operator-a", userPassword)
	viewer := x.createUserRole(t, admin, "viewer-a", userPassword, "viewer")
	x.patchUser(t, admin, viewer.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{agentA}}})
	vc := x.signIn(t, "viewer-a", userPassword)

	w = x.do(t, http.MethodPost, "/api/v1/alerts/rules", ruleBody(agentB, dest), admin)
	ruleB := decodeRule(t, w.Body)

	for _, c := range []struct {
		name    string
		method  string
		path    string
		body    any
		cookies []*http.Cookie
		want    int
	}{
		{"viewer lists", http.MethodGet, "/api/v1/alerts/rules", nil, vc, http.StatusOK},
		{"viewer may not create", http.MethodPost, "/api/v1/alerts/rules", ruleBody(agentA, dest), vc, http.StatusForbidden},
		{"viewer may not run", http.MethodPost, "/api/v1/alerts/runs", map[string]any{"ruleIds": []string{ruleA.Id}}, vc, http.StatusForbidden},
		{"operator reads its agent's rule", http.MethodGet, "/api/v1/alerts/rules/" + ruleA.Id, nil, opc, http.StatusOK},
		{"operator reads a rule over every agent", http.MethodGet, "/api/v1/alerts/rules/" + every.Id, nil, opc, http.StatusOK},
		{"operator may not read another agent's rule", http.MethodGet, "/api/v1/alerts/rules/" + ruleB.Id, nil, opc, http.StatusForbidden},
		{"operator may not create on another agent", http.MethodPost, "/api/v1/alerts/rules", ruleBody(agentB, dest), opc, http.StatusForbidden},
		{"operator may not create over every agent", http.MethodPost, "/api/v1/alerts/rules", ruleBody(nil, dest), opc, http.StatusForbidden},
		{"operator may not move a rule to another agent", http.MethodPatch, "/api/v1/alerts/rules/" + ruleA.Id, map[string]any{"agentId": agentB}, opc, http.StatusForbidden},
		{"operator may not change a rule over every agent", http.MethodPatch, "/api/v1/alerts/rules/" + every.Id, map[string]any{"enabled": false}, opc, http.StatusForbidden},
		{"operator may not delete a rule over every agent", http.MethodDelete, "/api/v1/alerts/rules/" + every.Id, nil, opc, http.StatusForbidden},
		{"operator may not run every rule", http.MethodPost, "/api/v1/alerts/runs", map[string]any{}, opc, http.StatusForbidden},
		{"operator may not run another agent's rule", http.MethodPost, "/api/v1/alerts/runs", map[string]any{"ruleIds": []string{ruleB.Id}}, opc, http.StatusForbidden},
		{"operator changes its agent's rule", http.MethodPatch, "/api/v1/alerts/rules/" + ruleA.Id, map[string]any{"windowMinutes": 10}, opc, http.StatusOK},
		{"operator tests its agent's rule", http.MethodPost, "/api/v1/alerts/rules/" + ruleA.Id + "/test", nil, opc, http.StatusOK},
		{"signed out", http.MethodGet, "/api/v1/alerts/rules", nil, nil, http.StatusUnauthorized},
	} {
		t.Run(c.name, func(t *testing.T) {
			if w := x.do(t, c.method, c.path, c.body, c.cookies); w.Code != c.want {
				t.Fatalf("%s %s = %d %s, want %d", c.method, c.path, w.Code, w.Body, c.want)
			}
		})
	}

	// The operator's list holds its agent's rule and the rule over every
	// agent, not the other agent's.
	w = x.do(t, http.MethodGet, "/api/v1/alerts/rules?limit=1", nil, opc)
	var page gen.AlertRulePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	ids := []string{page.Items[0].Id}
	for page.NextCursor.IsSpecified() && !page.NextCursor.IsNull() {
		w = x.do(t, http.MethodGet, "/api/v1/alerts/rules?limit=1&cursor="+page.NextCursor.MustGet(), nil, opc)
		page = gen.AlertRulePage{}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Items {
			ids = append(ids, r.Id)
		}
	}
	if len(ids) != 2 || ids[0] != ruleA.Id || ids[1] != every.Id {
		t.Fatalf("operator list = %v", ids)
	}

	// Testing the rule over every agent shows only the operator's agent.
	w = x.do(t, http.MethodPost, "/api/v1/alerts/rules/"+every.Id+"/test", nil, opc)
	var res struct {
		Triggered bool `json:"triggered"`
		Agents    []struct {
			AgentID  string           `json:"agentId"`
			Status   string           `json:"status"`
			Reason   *string          `json:"reason"`
			Measures []map[string]any `json:"measures"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Agents) != 1 || res.Agents[0].AgentID != agentA || res.Agents[0].Status != "unknown" ||
		res.Agents[0].Reason == nil || *res.Agents[0].Reason != "no_data" || res.Triggered || len(res.Agents[0].Measures) != 2 {
		t.Fatalf("test result = %s", w.Body)
	}

	// An API token scoped to alerts:read cannot change rules; one with
	// alerts:write can.
	readTok := x.createToken(t, opc, map[string]any{"name": "synthetic-read", "scopes": []string{"alerts:read"}})
	if w := x.withToken(t, http.MethodPost, "/api/v1/alerts/rules", "X-TLD-Token", readTok.Token, ruleBody(agentA, dest)); w.Code != http.StatusForbidden {
		t.Fatalf("read token create = %d %s", w.Code, w.Body)
	}
	writeTok := x.createToken(t, opc, map[string]any{"name": "synthetic-write", "scopes": []string{"alerts:read", "alerts:write"}})
	if w := x.withToken(t, http.MethodPost, "/api/v1/alerts/rules", "X-TLD-Token", writeTok.Token, ruleBody(agentA, dest)); w.Code != http.StatusCreated {
		t.Fatalf("write token create = %d %s", w.Code, w.Body)
	}
}

// TestAlertRunConflict: a run is queued at once with 202; another while it
// waits answers 409 alert_run_in_progress (P6).
func TestAlertRunConflict(t *testing.T) {
	x, admin, agentA, _, dest := alertSite(t)
	rule := decodeRule(t, x.do(t, http.MethodPost, "/api/v1/alerts/rules", ruleBody(agentA, dest), admin).Body)
	w := x.do(t, http.MethodPost, "/api/v1/alerts/runs", map[string]any{"ruleIds": []string{rule.Id}}, admin)
	if w.Code != http.StatusAccepted {
		t.Fatalf("run = %d %s", w.Code, w.Body)
	}
	var run gen.AlertRun
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "queued" || !run.Triggered.IsNull() || !run.StartedAt.IsNull() || len(run.RuleIds) != 1 {
		t.Fatalf("run = %s", w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/alerts/runs", nil, admin)
	if w.Code != http.StatusConflict || errorBody(t, w).Error != "alert_run_in_progress" {
		t.Fatalf("second run = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/alerts/runs/"+run.Id, nil, admin); w.Code != http.StatusOK {
		t.Fatalf("get run = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/alerts/runs/run_missing", nil, admin); w.Code != http.StatusNotFound {
		t.Fatalf("missing run = %d %s", w.Code, w.Body)
	}
}

// TestRuleAPIValidation: the rule checks answer 400 naming the field, a
// destination or agent that does not exist answers 422.
func TestRuleAPIValidation(t *testing.T) {
	x, admin, agentA, _, dest := alertSite(t)
	edit := func(f func(map[string]any)) map[string]any {
		b := ruleBody(agentA, dest)
		f(b)
		return b
	}
	for _, c := range []struct {
		name  string
		body  map[string]any
		code  int
		field string
	}{
		{"interval rule without interval", edit(func(b map[string]any) { b["triggerType"] = "interval" }), 400, "interval"},
		{"threshold rule without threshold", edit(func(b map[string]any) {
			b["parameters"] = []map[string]any{{"parameter": "top_hosts"}}
		}), 400, "parameters"},
		{"threshold on a list", edit(func(b map[string]any) {
			b["parameters"] = []map[string]any{{"parameter": "error_rate", "threshold": 1}, {"parameter": "top_hosts", "threshold": 1}}
		}), 400, "parameters[1].threshold"},
		{"unknown destination", edit(func(b map[string]any) { b["destinationIds"] = []string{"dst_missing"} }), 422, "destinationIds"},
		{"unknown agent", edit(func(b map[string]any) { b["agentId"] = "agt_missing" }), 422, "agentId"},
		{"unknown field", edit(func(b map[string]any) { b["webhook_ids"] = []string{dest} }), 400, ""},
		{"unknown parameter", edit(func(b map[string]any) {
			b["parameters"] = []map[string]any{{"parameter": "cpu", "threshold": 1}}
		}), 400, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := x.do(t, http.MethodPost, "/api/v1/alerts/rules", c.body, admin)
			if w.Code != c.code {
				t.Fatalf("= %d %s, want %d", w.Code, w.Body, c.code)
			}
			if c.field != "" {
				var got string
				if d := errorBody(t, w).Details; d != nil {
					got, _ = (*d)["field"].(string)
				}
				if got != c.field {
					t.Fatalf("field = %q in %s, want %s", got, w.Body, c.field)
				}
			}
		})
	}
	// A daily summary takes its defaults.
	b := ruleBody(agentA, dest)
	b["triggerType"], b["parameters"] = "daily_summary", []map[string]any{{"parameter": "top_status_codes"}}
	delete(b, "windowMinutes")
	w := x.do(t, http.MethodPost, "/api/v1/alerts/rules", b, admin)
	if w.Code != http.StatusCreated {
		t.Fatalf("daily = %d %s", w.Code, w.Body)
	}
	if r := decodeRule(t, w.Body); r.ScheduleTimeUtc.MustGet() != "09:00" || r.WindowMinutes != 1440 || !r.Interval.IsNull() {
		t.Fatalf("daily rule = %s", w.Body)
	}
	if w := x.do(t, http.MethodPatch, "/api/v1/alerts/rules/rule_missing", map[string]any{"enabled": false}, admin); w.Code != http.StatusNotFound {
		t.Fatalf("patch missing = %d %s", w.Code, w.Body)
	}
}

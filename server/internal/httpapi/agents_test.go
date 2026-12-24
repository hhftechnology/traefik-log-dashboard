package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v4"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/streamcheck"
)

// Synthetic agent tokens: test fixtures, not real secrets.
const (
	agentToken    = "synthetic-agent-token-0001"
	envAgentToken = "synthetic-env-agent-token-0002"
	newAgentToken = "synthetic-agent-token-0003"
	envAgentID    = "agent-env-edge"
	envAgentURL   = "http://env.example.test:5000"
)

// contract compiles schemas of api/openapi.yaml, so answers can be checked
// against the contract itself.
var contract = sync.OnceValues(func() (*jsonschema.Compiler, error) {
	raw, err := os.ReadFile(filepath.Join(streamcheck.APIDir(), "openapi.yaml"))
	if err != nil {
		return nil, err
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.UseRegexpEngine(func(pattern string) (jsonschema.Regexp, error) {
		// Go caps a repeat at 1000; the cursor's length limit is left
		// out of the pattern here.
		return regexp.Compile(strings.ReplaceAll(pattern, "{1,1024}", "+"))
	})
	if err := c.AddResource("file:///openapi.json", v); err != nil {
		return nil, err
	}
	return c, nil
})

var schemaMu sync.Mutex

// matchesSchema fails the test unless body is valid against the named
// component schema of the contract.
func matchesSchema(t *testing.T, name string, body []byte) {
	t.Helper()
	c, err := contract()
	if err != nil {
		t.Fatalf("load the contract: %v", err)
	}
	schemaMu.Lock()
	sch, err := c.Compile("file:///openapi.json#/components/schemas/" + name)
	schemaMu.Unlock()
	if err != nil {
		t.Fatalf("compile %s: %v", name, err)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("%s body is not JSON: %s", name, body)
	}
	if err := sch.Validate(v); err != nil {
		t.Fatalf("%s body does not match the contract: %v\n%s", name, err, body)
	}
}

// expect sends a request and fails unless the status is want.
func (x *site) expect(t *testing.T, method, path string, body any, cookies []*http.Cookie, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := x.do(t, method, path, body, cookies)
	if w.Code != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, w.Code, w.Body, want)
	}
	return w
}

func decodeAs[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, w.Body)
	}
	return v
}

func (x *site) createAgent(t *testing.T, admin []*http.Cookie, body map[string]any) gen.Agent {
	t.Helper()
	w := x.expect(t, http.MethodPost, "/api/v1/agents", body, admin, http.StatusCreated)
	matchesSchema(t, "Agent", w.Body.Bytes())
	return decodeAs[gen.Agent](t, w)
}

// addEnvAgent registers an agent the way the environment does at start.
func (x *site) addEnvAgent(t *testing.T) {
	t.Helper()
	if _, err := x.store.Agents().SyncEnv(context.Background(), []store.EnvAgent{
		{ID: envAgentID, Name: "env edge", URL: envAgentURL, Token: envAgentToken},
	}); err != nil {
		t.Fatal(err)
	}
}

// createLimitedUser has the administrator create a viewer who sees only
// the agents given and holds the grants given, and signs it in.
func (x *site) createLimitedUser(t *testing.T, admin []*http.Cookie, username string, agentIDs []string, grants []string) []*http.Cookie {
	t.Helper()
	if grants == nil {
		grants = []string{}
	}
	x.expect(t, http.MethodPost, "/api/v1/users", map[string]any{
		"username": username, "role": "viewer", "password": userPassword,
		"agentAccess": map[string]any{"all": false, "agentIds": agentIDs},
		"grants":      grants,
	}, admin, http.StatusCreated)
	return x.signIn(t, username, userPassword)
}

func noToken(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	for _, tok := range []string{agentToken, envAgentToken, newAgentToken} {
		if strings.Contains(w.Body.String(), tok) {
			t.Fatalf("%s answer holds a token: %s", what, w.Body)
		}
	}
}

// mustOK returns v, or fails the test with err.
func mustOK[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// TestAgentTokenNeverReturned is the reproduce-first test for v3's
// serializeAgent, which sent each agent's token to the browser: no answer
// of the agent API holds a token, only tokenSet.
func TestAgentTokenNeverReturned(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "edge-01", "url": "https://agent-01.example.test:5000", "token": agentToken})
	if a.TokenSet == nil || !*a.TokenSet {
		t.Fatalf("tokenSet = %v, want true", a.TokenSet)
	}
	path := "/api/v1/agents/" + a.Id
	for _, c := range []struct {
		what   string
		method string
		path   string
		body   any
		want   int
	}{
		{"list", http.MethodGet, "/api/v1/agents", nil, http.StatusOK},
		{"get", http.MethodGet, path, nil, http.StatusOK},
		{"get env", http.MethodGet, "/api/v1/agents/" + envAgentID, nil, http.StatusOK},
		{"update", http.MethodPatch, path, map[string]any{"name": "edge-renamed", "token": newAgentToken}, http.StatusOK},
		{"select", http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{a.Id, envAgentID}}, http.StatusOK},
		{"selection", http.MethodGet, "/api/v1/me/agent-selection", nil, http.StatusOK},
		{"export", http.MethodGet, "/api/v1/agents/export", nil, http.StatusOK},
		{"import", http.MethodPost, "/api/v1/agents/import", map[string]any{"format": "v4", "agents": []map[string]any{
			{"name": "dup", "url": "https://agent-01.example.test:5000", "token": agentToken},
		}}, http.StatusOK},
		{"bulk", http.MethodPost, "/api/v1/agents/bulk", map[string]any{"action": "disable", "agentIds": []string{a.Id, envAgentID}}, http.StatusOK},
		{"conflict", http.MethodPost, "/api/v1/agents", map[string]any{"name": "dup", "url": "https://agent-01.example.test:5000", "token": agentToken}, http.StatusConflict},
	} {
		w := x.expect(t, c.method, c.path, c.body, admin, c.want)
		noToken(t, c.what, w)
	}
	if strings.Contains(x.logs.String(), agentToken) || strings.Contains(x.logs.String(), newAgentToken) {
		t.Fatal("a token reached the log")
	}
	// Changes, imports and exports are written to the audit log, with
	// field names and counts and never values.
	want := map[audit.Action]string{
		audit.AgentCreated:   `{"token_set":true}`,
		audit.AgentUpdated:   `"fields":["name","token"]`,
		audit.AgentsImported: `{"format":"v4","skipped":1,"on_conflict":"skip"}`,
		audit.AgentsExported: `{"records":1}`,
	}
	for action, detail := range want {
		ev := x.events(t, action)
		if len(ev) == 0 || !strings.Contains(string(ev[len(ev)-1].Details), detail) {
			t.Fatalf("%s audit events = %+v, want details with %s", action, ev, detail)
		}
		for _, e := range ev {
			if strings.Contains(string(e.Details), "synthetic") || e.ActorID == "" {
				t.Fatalf("%s audit event = %+v", action, e)
			}
		}
	}
	if bulk := x.events(t, audit.AgentUpdated); !strings.Contains(string(bulk[0].Details), `"bulk":true`) {
		t.Fatalf("bulk change audit event = %+v", bulk[0])
	}
	// The token is kept and can be removed; tokenSet follows.
	if tok := mustOK[string](t)(x.store.Agents().Credential(context.Background(), a.Id)); tok != newAgentToken {
		t.Fatal("the new token was not stored")
	}
	w := x.expect(t, http.MethodPatch, path, map[string]any{"token": nil}, admin, http.StatusOK)
	if got := decodeAs[gen.Agent](t, w); got.TokenSet == nil || *got.TokenSet {
		t.Fatalf("tokenSet after removal = %v", got.TokenSet)
	}
}

// TestImportConflictReported is the reproduce-first test for v3's
// bulkImportAgents (INSERT OR IGNORE), which dropped a conflicting entry
// without a word: every entry that is not created is reported.
func TestImportConflictReported(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "edge-01", "url": "https://agent-01.example.test:5000"})
	w := x.expect(t, http.MethodPost, "/api/v1/agents/import", map[string]any{"format": "v3-browser", "agents": []map[string]any{
		{"name": "edge-01 again", "url": "https://AGENT-01.example.test:5000/"},
		{"name": "edge-02", "url": "https://agent-02.example.test:5000"},
	}}, admin, http.StatusOK)
	matchesSchema(t, "AgentImportResult", w.Body.Bytes())
	res := decodeAs[gen.AgentImportResult](t, w)
	if res.Created != 1 || len(res.Skipped) != 1 {
		t.Fatalf("import = %s", w.Body)
	}
	s := res.Skipped[0]
	if s.Index != 0 || s.Error != "agent_url_exists" || s.AgentId == nil || *s.AgentId != a.Id || s.Message == "" {
		t.Fatalf("skipped = %+v", s)
	}
}

func TestAgentCRUDContract(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{
		"name": "edge-01", "url": "https://agent-01.example.test:5000/", "token": agentToken,
		"enabled": false, "description": "Synthetic description.",
	})
	if a.Url != "https://agent-01.example.test:5000" || a.Enabled || a.Source != gen.Dashboard || a.Status != gen.AgentStatusUnknown ||
		!a.LastCheckedAt.IsNull() || a.Description.MustGet() != "Synthetic description." || a.CreatedAt.Time != a.UpdatedAt.Time {
		t.Fatalf("created = %+v", a)
	}
	b := x.createAgent(t, admin, map[string]any{"name": "edge-02", "url": "http://agent-02.example.test:5000"})
	if !b.Enabled || !b.Description.IsNull() || b.TokenSet == nil || *b.TokenSet {
		t.Fatalf("defaults = %+v", b)
	}

	w := x.expect(t, http.MethodGet, "/api/v1/agents", nil, admin, http.StatusOK)
	matchesSchema(t, "AgentPage", w.Body.Bytes())
	page := decodeAs[gen.AgentPage](t, w)
	ids := []string{}
	for _, it := range page.Items {
		ids = append(ids, it.Id)
	}
	if !slices.Equal(ids, []string{envAgentID, a.Id, b.Id}) || !page.NextCursor.IsNull() {
		t.Fatalf("list = %s", w.Body)
	}
	if page.Items[0].Source != gen.Environment {
		t.Fatalf("env agent source = %s", page.Items[0].Source)
	}
	// Pages follow the cursor and end with null.
	w = x.expect(t, http.MethodGet, "/api/v1/agents?limit=2", nil, admin, http.StatusOK)
	first := decodeAs[gen.AgentPage](t, w)
	if len(first.Items) != 2 || first.NextCursor.IsNull() {
		t.Fatalf("first page = %s", w.Body)
	}
	w = x.expect(t, http.MethodGet, "/api/v1/agents?limit=2&cursor="+first.NextCursor.MustGet(), nil, admin, http.StatusOK)
	matchesSchema(t, "AgentPage", w.Body.Bytes())
	second := decodeAs[gen.AgentPage](t, w)
	if len(second.Items) != 1 || second.Items[0].Id != b.Id || !second.NextCursor.IsNull() {
		t.Fatalf("second page = %s", w.Body)
	}
	if e := errorBody(t, x.expect(t, http.MethodGet, "/api/v1/agents?cursor=x1_bm9wZQ", nil, admin, http.StatusBadRequest)); e.Error != "cursor_invalid" {
		t.Fatalf("foreign cursor = %+v", e)
	}
	x.expect(t, http.MethodGet, "/api/v1/agents?limit=1001", nil, admin, http.StatusBadRequest)

	w = x.expect(t, http.MethodGet, "/api/v1/agents/"+a.Id, nil, admin, http.StatusOK)
	matchesSchema(t, "Agent", w.Body.Bytes())
	x.expect(t, http.MethodGet, "/api/v1/agents/agent-999", nil, admin, http.StatusNotFound)

	w = x.expect(t, http.MethodPatch, "/api/v1/agents/"+a.Id, map[string]any{
		"name": "edge-renamed", "enabled": true, "description": nil, "url": "https://agent-01b.example.test:5000",
	}, admin, http.StatusOK)
	matchesSchema(t, "Agent", w.Body.Bytes())
	u := decodeAs[gen.Agent](t, w)
	if u.Name != "edge-renamed" || !u.Enabled || !u.Description.IsNull() || u.Url != "https://agent-01b.example.test:5000" ||
		u.CreatedAt.Time != a.CreatedAt.Time || u.UpdatedAt.Before(a.UpdatedAt.Time) {
		t.Fatalf("updated = %+v", u)
	}
	for _, c := range []struct {
		body any
		want int
		code string
	}{
		{map[string]any{}, http.StatusUnprocessableEntity, "validation_failed"},
		{map[string]any{"url": "ftp://agent.example.test"}, http.StatusUnprocessableEntity, "validation_failed"},
		{map[string]any{"url": "https://user:secret@agent.example.test"}, http.StatusUnprocessableEntity, "validation_failed"},
		{map[string]any{"url": "https://agent.example.test/?token=x"}, http.StatusUnprocessableEntity, "validation_failed"},
		{map[string]any{"name": " "}, http.StatusUnprocessableEntity, "validation_failed"},
		{map[string]any{"token": ""}, http.StatusUnprocessableEntity, "validation_failed"},
		{map[string]any{"url": "http://agent-02.example.test:5000/"}, http.StatusConflict, "agent_url_exists"},
		{map[string]any{"color": "red"}, http.StatusBadRequest, "bad_request"},
	} {
		w := x.do(t, http.MethodPatch, "/api/v1/agents/"+a.Id, c.body, admin)
		if w.Code != c.want || errorBody(t, w).Error != c.code {
			t.Fatalf("patch %v = %d %s, want %d %s", c.body, w.Code, w.Body, c.want, c.code)
		}
		matchesSchema(t, "Error", w.Body.Bytes())
		if strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("refusal echoes the URL: %s", w.Body)
		}
	}
	x.expect(t, http.MethodDelete, "/api/v1/agents/"+b.Id, nil, admin, http.StatusNoContent)
	x.expect(t, http.MethodDelete, "/api/v1/agents/"+b.Id, nil, admin, http.StatusNotFound)
	x.expect(t, http.MethodGet, "/api/v1/agents/"+b.Id, nil, admin, http.StatusNotFound)
}

func TestAgentListFilteredByGrant(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "a", "url": "http://a.example.test:5000"})
	b := x.createAgent(t, admin, map[string]any{"name": "b", "url": "http://b.example.test:5000"})
	viewer := x.createLimitedUser(t, admin, userName, []string{b.Id}, nil)
	w := x.expect(t, http.MethodGet, "/api/v1/agents", nil, viewer, http.StatusOK)
	page := decodeAs[gen.AgentPage](t, w)
	if len(page.Items) != 1 || page.Items[0].Id != b.Id {
		t.Fatalf("viewer list = %s", w.Body)
	}
	x.expect(t, http.MethodGet, "/api/v1/agents/"+b.Id, nil, viewer, http.StatusOK)
	x.expect(t, http.MethodGet, "/api/v1/agents/"+a.Id, nil, viewer, http.StatusForbidden)
	x.expect(t, http.MethodGet, "/api/v1/agents/"+envAgentID, nil, viewer, http.StatusForbidden)
	// An agent that does not exist answers like one the viewer may not see.
	x.expect(t, http.MethodGet, "/api/v1/agents/agent-999", nil, viewer, http.StatusForbidden)
}

func TestEnvAgentDeleteRejected(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	w := x.expect(t, http.MethodDelete, "/api/v1/agents/"+envAgentID, nil, admin, http.StatusConflict)
	if e := errorBody(t, w); e.Error != "agent_env_managed" {
		t.Fatalf("delete env agent = %s", w.Body)
	}
	matchesSchema(t, "Error", w.Body.Bytes())
	x.expect(t, http.MethodGet, "/api/v1/agents/"+envAgentID, nil, admin, http.StatusOK)
}

func TestEnvAgentPatchRejected(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	for _, body := range []map[string]any{
		{"name": "renamed"}, {"enabled": false}, {"token": nil}, {"description": "x"}, {"url": "http://other.example.test"},
	} {
		w := x.expect(t, http.MethodPatch, "/api/v1/agents/"+envAgentID, body, admin, http.StatusConflict)
		if e := errorBody(t, w); e.Error != "agent_env_managed" {
			t.Fatalf("patch env agent %v = %s", body, w.Body)
		}
	}
	got := mustOK[store.Agent](t)(x.store.Agents().Get(context.Background(), envAgentID))
	if got.Name != "env edge" || !got.Enabled || !got.HasToken {
		t.Fatalf("env agent changed: %+v", got)
	}
}

func importBody(onConflict string, dryRun bool, entries ...map[string]any) map[string]any {
	body := map[string]any{"format": "v4", "agents": entries, "dryRun": dryRun}
	if onConflict != "" {
		body["onConflict"] = onConflict
	}
	return body
}

func TestImportConflictPolicies(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "edge-01", "url": "https://agent-01.example.test:5000", "token": agentToken})
	entry := map[string]any{"name": "edge-01 imported", "url": "https://agent-01.example.test:5000", "enabled": false, "description": "Imported."}

	// skip, also the default, reports the conflict and changes nothing.
	for _, policy := range []string{"", "skip"} {
		w := x.expect(t, http.MethodPost, "/api/v1/agents/import", importBody(policy, false, entry), admin, http.StatusOK)
		res := decodeAs[gen.AgentImportResult](t, w)
		if res.Created != 0 || *res.Updated != 0 || len(res.Skipped) != 1 || res.Skipped[0].Error != "agent_url_exists" {
			t.Fatalf("onConflict %q = %s", policy, w.Body)
		}
	}
	if got := decodeAs[gen.Agent](t, x.expect(t, http.MethodGet, "/api/v1/agents/"+a.Id, nil, admin, http.StatusOK)); got.Name != "edge-01" {
		t.Fatalf("skip changed the agent: %+v", got)
	}

	// replace updates the registered agent and keeps its token, since the
	// entry has none.
	w := x.expect(t, http.MethodPost, "/api/v1/agents/import", importBody("replace", false, entry), admin, http.StatusOK)
	matchesSchema(t, "AgentImportResult", w.Body.Bytes())
	res := decodeAs[gen.AgentImportResult](t, w)
	if res.Created != 0 || *res.Updated != 1 || len(res.Skipped) != 0 || *res.DryRun {
		t.Fatalf("replace = %s", w.Body)
	}
	got := decodeAs[gen.Agent](t, x.expect(t, http.MethodGet, "/api/v1/agents/"+a.Id, nil, admin, http.StatusOK))
	if got.Name != "edge-01 imported" || got.Enabled || got.Description.MustGet() != "Imported." || got.TokenSet == nil || !*got.TokenSet {
		t.Fatalf("replaced = %+v", got)
	}
	if tok := mustOK[string](t)(x.store.Agents().Credential(context.Background(), a.Id)); tok != agentToken {
		t.Fatal("replace without a token dropped the stored token")
	}
	// An entry that repeats an earlier one is always a conflict.
	w = x.expect(t, http.MethodPost, "/api/v1/agents/import", importBody("replace", false,
		map[string]any{"name": "n1", "url": "http://new.example.test"},
		map[string]any{"name": "n2", "url": "http://new.example.test/"}), admin, http.StatusOK)
	res = decodeAs[gen.AgentImportResult](t, w)
	if res.Created != 1 || len(res.Skipped) != 1 || res.Skipped[0].Index != 1 || res.Skipped[0].Error != "agent_url_exists" {
		t.Fatalf("repeated entry = %s", w.Body)
	}
	w = x.do(t, http.MethodPost, "/api/v1/agents/import", importBody("rename", false, entry), admin)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown policy = %d %s", w.Code, w.Body)
	}
}

func TestImportDryRunWritesNothing(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "edge-01", "url": "https://agent-01.example.test:5000"})
	before := x.expect(t, http.MethodGet, "/api/v1/agents", nil, admin, http.StatusOK).Body.String()
	w := x.expect(t, http.MethodPost, "/api/v1/agents/import", importBody("replace", true,
		map[string]any{"name": "new", "url": "https://agent-02.example.test:5000", "token": agentToken},
		map[string]any{"name": "replaced", "url": "https://agent-01.example.test:5000"},
		map[string]any{"name": "bad", "url": "mailto:agent@example.test"},
	), admin, http.StatusOK)
	matchesSchema(t, "AgentImportResult", w.Body.Bytes())
	res := decodeAs[gen.AgentImportResult](t, w)
	if res.Created != 1 || *res.Updated != 1 || len(res.Skipped) != 1 || res.Skipped[0].Index != 2 ||
		res.Skipped[0].Error != "validation_failed" || !*res.DryRun {
		t.Fatalf("dry run = %s", w.Body)
	}
	if after := x.expect(t, http.MethodGet, "/api/v1/agents", nil, admin, http.StatusOK).Body.String(); after != before {
		t.Fatalf("dry run wrote:\nbefore %s\nafter  %s", before, after)
	}
	if got := mustOK[store.Agent](t)(x.store.Agents().Get(context.Background(), a.Id)); got.Name != "edge-01" {
		t.Fatalf("dry run replaced %+v", got)
	}
}

func TestImportRejectsEnvIDs(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	// An entry can't name an ID, an environment one included: IDs come
	// from the server.
	w := x.do(t, http.MethodPost, "/api/v1/agents/import", importBody("", false,
		map[string]any{"id": envAgentID, "name": "x", "url": "http://x.example.test"}), admin)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("entry with an id = %d %s", w.Code, w.Body)
	}
	// The environment agent's URL is never imported or replaced.
	for _, policy := range []string{"skip", "replace"} {
		w := x.expect(t, http.MethodPost, "/api/v1/agents/import", importBody(policy, false,
			map[string]any{"name": "takeover", "url": envAgentURL}), admin, http.StatusOK)
		res := decodeAs[gen.AgentImportResult](t, w)
		if res.Created != 0 || *res.Updated != 0 || len(res.Skipped) != 1 || res.Skipped[0].Error != "agent_env_managed" ||
			*res.Skipped[0].AgentId != envAgentID {
			t.Fatalf("onConflict %s = %s", policy, w.Body)
		}
	}
	if got := mustOK[store.Agent](t)(x.store.Agents().Get(context.Background(), envAgentID)); got.Name != "env edge" {
		t.Fatalf("env agent changed: %+v", got)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	var ids []string
	for _, body := range []map[string]any{
		{"name": "edge-01", "url": "https://agent-01.example.test:5000", "token": agentToken, "description": "First."},
		{"name": "edge-02", "url": "http://agent-02.example.test:5000", "enabled": false},
		{"name": "edge-03", "url": "http://198.51.100.7:5000"},
	} {
		ids = append(ids, x.createAgent(t, admin, body).Id)
	}
	w := x.expect(t, http.MethodGet, "/api/v1/agents/export", nil, admin, http.StatusOK)
	matchesSchema(t, "AgentExport", w.Body.Bytes())
	noToken(t, "export", w)
	exp := decodeAs[gen.AgentExport](t, w)
	if exp.Format != "v4" || len(exp.Agents) != 3 || exp.Agents[0].Name != "edge-01" || exp.Agents[1].Enabled {
		t.Fatalf("export = %s", w.Body)
	}
	x.expect(t, http.MethodPost, "/api/v1/agents/bulk", map[string]any{"action": "delete", "agentIds": ids}, admin, http.StatusOK)

	// The export, without its time, is an import document as it stands.
	doc := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "exportedAt")
	res := decodeAs[gen.AgentImportResult](t, x.expect(t, http.MethodPost, "/api/v1/agents/import", doc, admin, http.StatusOK))
	if res.Created != 3 || len(res.Skipped) != 0 {
		t.Fatalf("import of the export = %+v", res)
	}
	again := decodeAs[gen.AgentExport](t, x.expect(t, http.MethodGet, "/api/v1/agents/export", nil, admin, http.StatusOK))
	before, _ := json.Marshal(exp.Agents)
	after, _ := json.Marshal(again.Agents)
	if !bytes.Equal(before, after) {
		t.Fatalf("round trip changed the agents:\n%s\n%s", before, after)
	}
	// Tokens don't travel: the imported agents have none.
	list := decodeAs[gen.AgentPage](t, x.expect(t, http.MethodGet, "/api/v1/agents", nil, admin, http.StatusOK))
	for _, it := range list.Items {
		if it.Source == gen.Dashboard && *it.TokenSet {
			t.Fatalf("imported agent has a token: %+v", it)
		}
	}
}

func TestBulkOperationAtomic(t *testing.T) {
	x := newSite(t)
	x.addEnvAgent(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "a", "url": "http://a.example.test"})
	b := x.createAgent(t, admin, map[string]any{"name": "b", "url": "http://b.example.test"})
	w := x.expect(t, http.MethodPost, "/api/v1/agents/bulk", map[string]any{
		"action": "disable", "agentIds": []string{a.Id, "agent-999", envAgentID, b.Id},
	}, admin, http.StatusOK)
	matchesSchema(t, "AgentBulkResult", w.Body.Bytes())
	res := decodeAs[gen.AgentBulkResult](t, w)
	want := []struct {
		id   string
		ok   bool
		code string
	}{{a.Id, true, ""}, {"agent-999", false, "not_found"}, {envAgentID, false, "agent_env_managed"}, {b.Id, true, ""}}
	if len(res.Items) != len(want) {
		t.Fatalf("bulk = %s", w.Body)
	}
	for i, it := range res.Items {
		code := ""
		if v, err := it.Error.Get(); err == nil {
			code = v
		}
		if it.AgentId != want[i].id || it.Ok != want[i].ok || code != want[i].code {
			t.Fatalf("item %d = %+v, want %+v", i, it, want[i])
		}
	}
	for _, id := range []string{a.Id, b.Id} {
		if got := mustOK[store.Agent](t)(x.store.Agents().Get(context.Background(), id)); got.Enabled {
			t.Fatalf("%s still enabled", id)
		}
	}

	// A caller who may not see one of the agents changes none of them.
	limited := x.createLimitedUser(t, admin, userName, []string{a.Id}, []string{"agents:write"})
	w = x.expect(t, http.MethodPost, "/api/v1/agents/bulk", map[string]any{"action": "delete", "agentIds": []string{a.Id, b.Id}},
		limited, http.StatusForbidden)
	matchesSchema(t, "Error", w.Body.Bytes())
	for _, id := range []string{a.Id, b.Id} {
		if _, err := x.store.Agents().Get(context.Background(), id); err != nil {
			t.Fatalf("refused bulk call deleted %s", id)
		}
	}
	for _, body := range []map[string]any{
		{"action": "rename", "agentIds": []string{a.Id}},
		{"action": "delete", "agentIds": []string{}},
		{"action": "delete", "agentIds": []string{a.Id, a.Id}},
	} {
		if w := x.do(t, http.MethodPost, "/api/v1/agents/bulk", body, admin); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bulk %v = %d %s", body, w.Code, w.Body)
		}
	}
}

func TestEnvOnlyModeBlocksMutations(t *testing.T) {
	x := newSite(t, siteOptions{agentsEnvOnly: true})
	x.addEnvAgent(t)
	left := mustOK[store.Agent](t)(x.store.Agents().Create(context.Background(), store.NewAgent{Name: "left", URL: "http://left.example.test"}))
	admin := x.signIn(t, adminName, adminPassword)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/agents", map[string]any{"name": "x", "url": "http://x.example.test"}},
		{http.MethodPatch, "/api/v1/agents/" + left.ID, map[string]any{"name": "x"}},
		{http.MethodPatch, "/api/v1/agents/" + envAgentID, map[string]any{"name": "x"}},
		{http.MethodDelete, "/api/v1/agents/" + left.ID, nil},
		{http.MethodPost, "/api/v1/agents/import", importBody("", false, map[string]any{"name": "x", "url": "http://x.example.test"})},
	} {
		w := x.expect(t, c.method, c.path, c.body, admin, http.StatusConflict)
		if e := errorBody(t, w); e.Error != "agents_env_only" {
			t.Fatalf("%s %s = %s", c.method, c.path, w.Body)
		}
	}
	w := x.expect(t, http.MethodPost, "/api/v1/agents/bulk", map[string]any{"action": "delete", "agentIds": []string{left.ID}}, admin, http.StatusOK)
	res := decodeAs[gen.AgentBulkResult](t, w)
	if res.Items[0].Ok || res.Items[0].Error.MustGet() != "agents_env_only" {
		t.Fatalf("bulk = %s", w.Body)
	}
	list := decodeAs[gen.AgentPage](t, x.expect(t, http.MethodGet, "/api/v1/agents", nil, admin, http.StatusOK))
	if len(list.Items) != 2 {
		t.Fatalf("list = %+v", list)
	}
	x.expect(t, http.MethodGet, "/api/v1/agents/export", nil, admin, http.StatusOK)
	x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{envAgentID}}, admin, http.StatusOK)
}

// TestMutationsRequireAgentsAdmin checks that every change, and the
// export, needs agents:write, which only administrators hold by role.
func TestMutationsRequireAgentsAdmin(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "a", "url": "http://a.example.test"})
	viewer := x.createLimitedUser(t, admin, userName, []string{a.Id}, nil)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/agents", map[string]any{"name": "x", "url": "http://x.example.test"}},
		{http.MethodPatch, "/api/v1/agents/" + a.Id, map[string]any{"name": "x"}},
		{http.MethodDelete, "/api/v1/agents/" + a.Id, nil},
		{http.MethodPost, "/api/v1/agents/bulk", map[string]any{"action": "disable", "agentIds": []string{a.Id}}},
		{http.MethodPost, "/api/v1/agents/import", importBody("", false, map[string]any{"name": "x", "url": "http://x.example.test"})},
		{http.MethodGet, "/api/v1/agents/export", nil},
	} {
		w := x.expect(t, c.method, c.path, c.body, viewer, http.StatusForbidden)
		if d := errorBody(t, w).Details; d == nil || (*d)["permission"] != "agents:write" {
			t.Fatalf("%s %s = %s", c.method, c.path, w.Body)
		}
	}
	list := mustOK[[]store.Agent](t)(x.store.Agents().List(context.Background()))
	if len(list) != 1 || list[0].Name != "a" {
		t.Fatalf("a refused call changed the registry: %+v", list)
	}
}

func TestSelectionPerUser(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	a := x.createAgent(t, admin, map[string]any{"name": "a", "url": "http://a.example.test"})
	b := x.createAgent(t, admin, map[string]any{"name": "b", "url": "http://b.example.test"})
	viewer := x.createLimitedUser(t, admin, userName, []string{a.Id}, nil)

	// Before anything is set: no agent and a null time, never a fallback.
	w := x.expect(t, http.MethodGet, "/api/v1/me/agent-selection", nil, viewer, http.StatusOK)
	matchesSchema(t, "AgentSelection", w.Body.Bytes())
	if sel := decodeAs[gen.AgentSelection](t, w); len(sel.AgentIds) != 0 || !sel.UpdatedAt.IsNull() {
		t.Fatalf("unset selection = %s", w.Body)
	}
	w = x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{b.Id, a.Id}}, admin, http.StatusOK)
	matchesSchema(t, "AgentSelection", w.Body.Bytes())
	x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{a.Id}}, viewer, http.StatusOK)
	// A viewer can't select an agent it may not see, nor one that is
	// missing: both answer 403.
	x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{b.Id}}, viewer, http.StatusForbidden)
	x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{"agent-999"}}, viewer, http.StatusForbidden)
	x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{"agent-999"}}, admin, http.StatusUnprocessableEntity)
	x.expect(t, http.MethodPut, "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{a.Id, a.Id}}, admin, http.StatusUnprocessableEntity)

	sel := decodeAs[gen.AgentSelection](t, x.expect(t, http.MethodGet, "/api/v1/me/agent-selection", nil, admin, http.StatusOK))
	if !slices.Equal(sel.AgentIds, []string{b.Id, a.Id}) || sel.UpdatedAt.IsNull() {
		t.Fatalf("admin selection = %+v", sel)
	}
	sel = decodeAs[gen.AgentSelection](t, x.expect(t, http.MethodGet, "/api/v1/me/agent-selection", nil, viewer, http.StatusOK))
	if !slices.Equal(sel.AgentIds, []string{a.Id}) {
		t.Fatalf("viewer selection = %+v", sel)
	}
	// Deleting an agent takes it out of the selection; nothing replaces it.
	x.expect(t, http.MethodDelete, "/api/v1/agents/"+b.Id, nil, admin, http.StatusNoContent)
	sel = decodeAs[gen.AgentSelection](t, x.expect(t, http.MethodGet, "/api/v1/me/agent-selection", nil, admin, http.StatusOK))
	if !slices.Equal(sel.AgentIds, []string{a.Id}) {
		t.Fatalf("admin selection after delete = %+v", sel)
	}
	// Losing access hides the agent from the answer.
	viewerID := ""
	for _, u := range decodeAs[gen.UserPage](t, x.expect(t, http.MethodGet, "/api/v1/users", nil, admin, http.StatusOK)).Items {
		if u.Username == userName {
			viewerID = u.Id
		}
	}
	x.expect(t, http.MethodPatch, "/api/v1/users/"+viewerID, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{}}}, admin, http.StatusOK)
	sel = decodeAs[gen.AgentSelection](t, x.expect(t, http.MethodGet, "/api/v1/me/agent-selection", nil, viewer, http.StatusOK))
	if len(sel.AgentIds) != 0 {
		t.Fatalf("viewer selection after losing access = %+v", sel)
	}
}

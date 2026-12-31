package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// fakeAgent answers the agent's v1 routes with canned JSON and records
// every request it gets.
type fakeAgent struct {
	srv *httptest.Server

	mu   sync.Mutex
	reqs []*http.Request
	// answer, when set, answers instead of the canned routes.
	answer func(w http.ResponseWriter, r *http.Request) bool
}

const fakeAgentToken = "synthetic-agent-token"

var fakeAgentPages = map[string]string{
	agentclient.OpSystem: `{"monitoring":"enabled","collectedAt":"2026-01-02T03:04:05.678Z","cpu":{"usagePercent":12.5,"cores":4},` +
		`"memory":{"totalBytes":1000,"usedBytes":400},"disks":[{"path":"/var/log/traefik","mountPoint":"/var/log","totalBytes":5000,"usedBytes":100}]}`,
	agentclient.OpAccessLogs: `{"items":[{"id":"rec1","time":"2026-01-02T03:04:05.678Z","clientIp":"203.0.113.7","method":"GET","host":"app.example.test",` +
		`"path":"/a","status":200,"durationMs":12,"sizeBytes":512,"service":"app@docker","router":"r@docker","entryPoint":"websecure"},` +
		`{"id":"rec2","time":"2026-01-02T03:04:04.000Z","clientIp":"not-an-ip","method":null,"host":"","path":null,"status":999,"durationMs":-1,"sizeBytes":null,"service":null,"router":null,"entryPoint":null},` +
		`{"id":"rec3","time":"no time"}],"nextCursor":"agentcursor1"}`,
	agentclient.OpErrorLogs: `{"items":[{"time":"2026-01-02T03:04:05.000Z","level":"error","message":"boom","source":"docker"},` +
		`{"time":"2026-01-02T03:04:04.000Z","level":"loud","message":"x","source":null}],"nextCursor":null}`,
	agentclient.OpLogFiles: `{"items":[{"name":"access.log","kind":"access","compressed":false,"sizeBytes":10,"modifiedAt":"2026-01-02T03:04:05.678Z"},` +
		`{"name":"../etc","kind":"access","compressed":false,"sizeBytes":1,"modifiedAt":"x"},{"name":"traefik.log","kind":"error","compressed":false,"sizeBytes":5,"modifiedAt":"2026-01-02T03:04:05.678Z"}]}`,
	agentclient.OpLogFile + "/access.log": `{"items":[],"nextCursor":null}`,
}

func newFakeAgent(t *testing.T) *fakeAgent {
	t.Helper()
	fa := &fakeAgent{}
	fa.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fa.mu.Lock()
		fa.reqs = append(fa.reqs, r.Clone(context.Background()))
		answer := fa.answer
		fa.mu.Unlock()
		if answer != nil && answer(w, r) {
			return
		}
		if r.Header.Get(agentclient.AgentTokenHeader) != fakeAgentToken {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized","message":"no"}`))
			return
		}
		body, ok := fakeAgentPages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(fa.srv.Close)
	return fa
}

func (fa *fakeAgent) requests() []*http.Request {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	return slices.Clone(fa.reqs)
}

func (fa *fakeAgent) reset() {
	fa.mu.Lock()
	fa.reqs = nil
	fa.mu.Unlock()
}

// storeOps resolves agents from the site's store, as the process does,
// with a short operation timeout for the tests.
type storeOps struct {
	agents  store.Agents
	timeout time.Duration
}

func (s storeOps) AgentClient(ctx context.Context, id string) (*agentclient.Client, error) {
	a, err := s.agents.Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, httpapi.ErrAgentNotFound
	case err != nil:
		return nil, err
	case !a.Enabled:
		return nil, httpapi.ErrAgentDisabled
	}
	token := ""
	if a.HasToken {
		if token, err = s.agents.Credential(ctx, id); err != nil {
			return nil, err
		}
	}
	return agentclient.New(a.URL, token, agentclient.Options{OpTimeout: s.timeout, ConnectTimeout: s.timeout})
}

// opsSite registers a1 and a2 at their fake agents, with the fake token.
func opsSite(t *testing.T, timeout time.Duration, urls map[string]string) *site {
	t.Helper()
	return newSite(t, siteOptions{agentOps: func(t *testing.T, s store.Store) httpapi.AgentOpsSource {
		for _, id := range slices.Sorted(maps.Keys(urls)) {
			tok := fakeAgentToken
			if _, err := s.Agents().Create(context.Background(), store.NewAgent{ID: id, Name: id, URL: urls[id], Token: tok}); err != nil {
				t.Fatal(err)
			}
		}
		return storeOps{agents: s.Agents(), timeout: timeout}
	}})
}

func errorOf(t *testing.T, w *httptest.ResponseRecorder) gen.Error {
	t.Helper()
	var e gen.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("not an Error body: %s", w.Body)
	}
	return e
}

// TestForwardedOperationsAllowlist: each operation reaches exactly its own
// agent route, with only its named parameters; any other path under an
// agent is a typed 404 and no request reaches the agent (v3 forwarded any
// path under /api/logs and /api/system).
func TestForwardedOperationsAllowlist(t *testing.T) {
	fa := newFakeAgent(t)
	x := opsSite(t, time.Second, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)

	for _, path := range []string{
		"/api/v1/agents/a1/api/logs/access",
		"/api/v1/agents/a1/logs/status",
		"/api/v1/agents/a1/system/resources",
		"/api/v1/agents/a1/api/notify",
		"/api/v1/agents/a1/logs/access/extra/segments",
		"/api/v1/agents/a1/stream",
		"/api/v1/agents/a1/resources",
	} {
		w := x.do(t, http.MethodGet, path, nil, admin)
		if w.Code != http.StatusNotFound || errorOf(t, w).Error != "not_found" {
			t.Errorf("%s = %d %s, want 404 not_found", path, w.Code, w.Body)
		}
	}
	if n := len(fa.requests()); n != 0 {
		t.Fatalf("unknown paths made %d agent requests", n)
	}

	cases := []struct {
		path, agentPath string
		allowed         []string
	}{
		{"/api/v1/agents/a1/system?position=-1", agentclient.OpSystem, nil},
		{"/api/v1/agents/a1/logs/access?limit=5&status=5xx&method=GET&host=h&service=s&router=r&pathPrefix=/p&position=-1&tail=true&filename=../x",
			agentclient.OpAccessLogs, []string{"from", "host", "limit", "method", "pathPrefix", "router", "service", "status", "to"}},
		{"/api/v1/agents/a1/logs/error?level=warn&lines=9", agentclient.OpErrorLogs, []string{"from", "level", "limit", "to"}},
		{"/api/v1/agents/a1/log-files?path=/etc", agentclient.OpLogFiles, nil},
		{"/api/v1/agents/a1/log-files/access.log?limit=2&position=0", agentclient.OpLogFile + "/access.log", []string{"limit"}},
	}
	for _, c := range cases {
		fa.reset()
		w := x.do(t, http.MethodGet, c.path, nil, admin)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", c.path, w.Code, w.Body)
		}
		reqs := fa.requests()
		if len(reqs) != 1 || reqs[0].URL.Path != c.agentPath || reqs[0].Method != http.MethodGet {
			t.Fatalf("%s reached the agent as %v", c.path, reqs)
		}
		keys := slices.Sorted(maps.Keys(reqs[0].URL.Query()))
		if !slices.Equal(keys, c.allowed) && (len(keys) != 0 || len(c.allowed) != 0) {
			t.Errorf("%s sent parameters %v, want %v", c.path, keys, c.allowed)
		}
	}
}

func TestForwardedPagesFollowTheContract(t *testing.T) {
	fa := newFakeAgent(t)
	x := opsSite(t, time.Second, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)

	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/access", nil, admin)
	var page gen.AccessLogPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(page.Items) != 2 || page.NextCursor.IsNull() {
		t.Fatalf("page %s", w.Body)
	}
	bad := page.Items[1]
	if !bad.ClientIp.IsNull() || !bad.Status.IsNull() || !bad.DurationMs.IsNull() || !bad.Host.IsNull() || !bad.CountryCode.IsNull() {
		t.Fatalf("out-of-range values kept: %s", w.Body)
	}
	if page.Items[0].Id == "rec1" || strings.Contains(w.Body.String(), "agentcursor1") {
		t.Fatalf("agent ids or cursors passed on unwrapped: %s", w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}

	// The next page sends the agent's cursor with the pinned interval.
	first := fa.requests()[0].URL.Query()
	fa.reset()
	next := page.NextCursor.MustGet()
	w = x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/access?cursor="+next, nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("second page = %d %s", w.Code, w.Body)
	}
	q := fa.requests()[0].URL.Query()
	if q.Get("cursor") != "agentcursor1" || q.Get("from") != first.Get("from") || q.Get("to") != first.Get("to") {
		t.Fatalf("second page sent %v (first %v)", q, first)
	}
	// The cursor is bound to its filters and resource.
	fa.reset()
	for _, path := range []string{
		"/api/v1/agents/a1/logs/access?status=404&cursor=" + next,
		"/api/v1/agents/a1/logs/error?cursor=" + next,
		"/api/v1/agents/a1/log-files/access.log?cursor=" + next,
		"/api/v1/agents/a1/logs/access?cursor=bm90LWEtY3Vyc29y",
	} {
		if w := x.do(t, http.MethodGet, path, nil, admin); w.Code != http.StatusBadRequest || errorOf(t, w).Error != "cursor_invalid" {
			t.Errorf("%s = %d %s, want 400 cursor_invalid", path, w.Code, w.Body)
		}
	}
	if n := len(fa.requests()); n != 0 {
		t.Fatalf("refused cursors made %d agent requests", n)
	}

	for _, path := range []string{
		"/api/v1/agents/a1/logs/access?limit=0",
		"/api/v1/agents/a1/logs/access?limit=1001",
		"/api/v1/agents/a1/logs/access?status=600",
		"/api/v1/agents/a1/logs/access?pathPrefix=nope",
		"/api/v1/agents/a1/logs/access?from=2026-01-02T03:04:05.678Z&to=2026-01-01T03:04:05.678Z",
	} {
		if w := x.do(t, http.MethodGet, path, nil, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", path, w.Code, w.Body)
		}
	}

	w = x.do(t, http.MethodGet, "/api/v1/agents/a1/log-files", nil, admin)
	var files gen.LogFileList
	if err := json.Unmarshal(w.Body.Bytes(), &files); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if files.FileCount != 2 || files.TotalSizeBytes.MustGet() != 15 || files.Items[0].Name != "access.log" {
		t.Fatalf("files %s", w.Body)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/agents/a1/log-files/..%2Fsecret", nil, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("dot segment file name = %d %s", w.Code, w.Body)
	}
}

// TestErrorLogsForwarded: the error page is forwarded with its level and
// mapped to the contract's levels.
func TestErrorLogsForwarded(t *testing.T) {
	fa := newFakeAgent(t)
	x := opsSite(t, time.Second, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/error?level=warn", nil, admin)
	var page gen.ErrorLogPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(page.Items) != 2 || page.Items[0].Level != "error" || page.Items[0].Source.MustGet() != "docker" || page.Items[1].Level != "unknown" || !page.NextCursor.IsNull() {
		t.Fatalf("page %s", w.Body)
	}
	if got := fa.requests()[0].URL.Query().Get("level"); got != "warn" {
		t.Fatalf("level sent %q", got)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/error?level=unknown", nil, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("level=unknown = %d", w.Code)
	}
}

// TestSystemMonitoringDisabledNot403 (#183): an agent with monitoring off
// is a 200 with monitoring disabled, null values and no disks, whatever the
// agent put beside it.
func TestSystemMonitoringDisabledNot403(t *testing.T) {
	fa := newFakeAgent(t)
	fa.answer = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"monitoring":"disabled","collectedAt":"2026-01-02T03:04:05.678Z","cpu":{"usagePercent":50,"cores":2},"memory":{"totalBytes":1,"usedBytes":1},"disks":[{"path":"/x","totalBytes":1,"usedBytes":1}]}`))
		return true
	}
	x := opsSite(t, time.Second, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/system", nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("= %d %s", w.Code, w.Body)
	}
	var s gen.AgentSystem
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Monitoring != "disabled" || !s.CollectedAt.IsNull() || !s.Cpu.Cores.IsNull() || !s.Memory.TotalBytes.IsNull() || len(s.Disks) != 0 || s.AgentId != "a1" {
		t.Fatalf("body %s", w.Body)
	}
	if !strings.Contains(w.Body.String(), `"disks":[]`) {
		t.Fatalf("disks must be an empty list: %s", w.Body)
	}

	fa.answer = nil
	w = x.do(t, http.MethodGet, "/api/v1/agents/a1/system", nil, admin)
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != http.StatusOK {
		t.Fatalf("enabled = %d %s", w.Code, w.Body)
	}
	if s.Monitoring != "enabled" || len(s.Disks) != 1 || s.Disks[0].Path != "/var/log/traefik" || s.Cpu.Cores.MustGet() != 4 {
		t.Fatalf("enabled body %s", w.Body)
	}
	if strings.Contains(w.Body.String(), "mountPoint") {
		t.Fatalf("a field outside the contract was passed on: %s", w.Body)
	}
}

// TestForwardingTimeouts: an agent that does not answer within the
// operation's timeout is 504 agent_timeout.
func TestForwardingTimeouts(t *testing.T) {
	fa := newFakeAgent(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	fa.answer = func(w http.ResponseWriter, r *http.Request) bool {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return true
	}
	x := opsSite(t, 200*time.Millisecond, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)
	start := time.Now()
	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/access", nil, admin)
	if w.Code != http.StatusGatewayTimeout || errorOf(t, w).Error != "agent_timeout" {
		t.Fatalf("= %d %s", w.Code, w.Body)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s", d)
	}
}

// TestAgentUnreachable502: every way an agent fails is a typed 502, and no
// message carries the agent's URL or token.
func TestAgentUnreachable502(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	refusing := newFakeAgent(t)
	refusing.answer = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized","message":"no"}`))
		return true
	}
	old := newFakeAgent(t) // a v3 agent: no v1 routes
	old.answer = func(w http.ResponseWriter, r *http.Request) bool { http.NotFound(w, r); return true }
	broken := newFakeAgent(t)
	broken.answer = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":`))
		return true
	}
	x := opsSite(t, 2*time.Second, map[string]string{
		"down": closedURL, "nohost": "http://agent-does-not-exist.invalid:5000",
		"refuses": refusing.srv.URL, "v3": old.srv.URL, "broken": broken.srv.URL,
	})
	admin := x.signIn(t, adminName, adminPassword)
	for id, want := range map[string]string{
		"down": "agent_unreachable", "nohost": "agent_unresolvable", "refuses": "agent_unauthorized",
		"v3": "agent_incompatible", "broken": "agent_incompatible",
	} {
		w := x.do(t, http.MethodGet, "/api/v1/agents/"+id+"/system", nil, admin)
		e := errorOf(t, w)
		if w.Code != http.StatusBadGateway || e.Error != want {
			t.Errorf("%s = %d %s, want 502 %s", id, w.Code, w.Body, want)
		}
		u, _ := url.Parse(closedURL)
		if strings.Contains(w.Body.String(), fakeAgentToken) || strings.Contains(w.Body.String(), u.Host) || strings.Contains(w.Body.String(), "127.0.0.1") {
			t.Errorf("%s: the answer names the agent's address or token: %s", id, w.Body)
		}
	}
	if w := x.do(t, http.MethodGet, "/api/v1/agents/a9/system", nil, admin); w.Code != http.StatusNotFound {
		t.Errorf("unknown agent = %d", w.Code)
	}
	if strings.Contains(x.logs.String(), fakeAgentToken) {
		t.Errorf("the token reached the server log")
	}
}

func TestDisabledAgentNotForwarded(t *testing.T) {
	fa := newFakeAgent(t)
	x := opsSite(t, time.Second, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)
	off := false
	if _, err := x.store.Agents().Update(context.Background(), "a1", store.AgentPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/access", nil, admin)
	if w.Code != http.StatusBadGateway || errorOf(t, w).Error != "agent_disabled" || len(fa.requests()) != 0 {
		t.Fatalf("disabled agent = %d %s, %d requests", w.Code, w.Body, len(fa.requests()))
	}
}

// TestCrossAgentForwardDenied: a viewer limited to a1 gets 403 for a2's
// operations and a2 hears nothing; a cursor of a1 does not read a2.
func TestCrossAgentForwardDenied(t *testing.T) {
	a1, a2 := newFakeAgent(t), newFakeAgent(t)
	x := opsSite(t, time.Second, map[string]string{"a1": a1.srv.URL, "a2": a2.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})
	viewer := x.signIn(t, userName, userPassword)

	for _, op := range []string{"system", "logs/access", "logs/error", "log-files", "log-files/access.log"} {
		if w := x.do(t, http.MethodGet, "/api/v1/agents/a2/"+op, nil, viewer); w.Code != http.StatusForbidden {
			t.Errorf("viewer, a2 %s = %d %s", op, w.Code, w.Body)
		}
	}
	if n := len(a2.requests()); n != 0 {
		t.Fatalf("a2 got %d requests from a viewer without access", n)
	}
	w := x.do(t, http.MethodGet, "/api/v1/agents/a1/logs/access", nil, viewer)
	if w.Code != http.StatusOK {
		t.Fatalf("viewer, a1 = %d %s", w.Code, w.Body)
	}
	var page gen.AccessLogPage
	_ = json.Unmarshal(w.Body.Bytes(), &page)
	w = x.do(t, http.MethodGet, "/api/v1/agents/a2/logs/access?cursor="+page.NextCursor.MustGet(), nil, admin)
	if w.Code != http.StatusBadRequest || errorOf(t, w).Error != "cursor_invalid" || len(a2.requests()) != 0 {
		t.Fatalf("a1's cursor on a2 = %d %s", w.Code, w.Body)
	}
}

// TestNoClientCredentialForwarded: what the caller sends to the dashboard,
// cookies, proxy tokens, forwarded identity and addresses, never reaches the
// agent; the agent sees exactly the allowlist (T09.8) and the transport's
// Accept-Encoding, with the agent's own credential.
func TestNoClientCredentialForwarded(t *testing.T) {
	fa := newFakeAgent(t)
	x := opsSite(t, time.Second, map[string]string{"a1": fa.srv.URL})
	admin := x.signIn(t, adminName, adminPassword)
	for _, op := range []string{"system", "logs/access", "logs/error", "log-files", "log-files/access.log"} {
		fa.reset()
		req := request(t, http.MethodGet, "/api/v1/agents/a1/"+op, nil, admin)
		req.AddCookie(&http.Cookie{Name: "other", Value: "client-cookie"})
		req.Header.Set("P-Access-Token-Id", "pangolin-id")
		req.Header.Set("P-Access-Token", "pangolin-secret")
		req.Header.Set("Remote-User", "someone")
		req.Header.Set("X-Forwarded-For", "198.51.100.9")
		req.Header.Set("X-Agent-Token", "client-chosen-agent-token")
		req.Header.Set("X-Request-Id", "01JTESTREQUEST")
		if w := x.serve(req); w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", op, w.Code, w.Body)
		}
		reqs := fa.requests()
		if len(reqs) != 1 {
			t.Fatalf("%s: %d agent requests", op, len(reqs))
		}
		h := reqs[0].Header
		want := slices.Sorted(slices.Values(append(slices.DeleteFunc(slices.Clone(agentclient.AllowedRequestHeaders),
			func(s string) bool { return s == "Last-Event-ID" }), "Accept-Encoding")))
		for i := range want {
			want[i] = http.CanonicalHeaderKey(want[i])
		}
		slices.Sort(want)
		if keys := slices.Sorted(maps.Keys(h)); !slices.Equal(keys, want) {
			t.Fatalf("%s: agent headers %v, want exactly %v", op, keys, want)
		}
		if h.Get(agentclient.AgentTokenHeader) != fakeAgentToken || h.Get("X-Request-Id") != "01JTESTREQUEST" {
			t.Fatalf("%s: agent headers %v", op, h)
		}
	}
}

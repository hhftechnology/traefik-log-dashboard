package policy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

// caller is one row of the matrix: who calls and what the policy knows
// about it.
type caller struct {
	name    string
	subject policy.Subject
	// perms is what the caller holds, written out from finalTable so the
	// expectation does not come from the code under test.
	perms []string
	// agents the caller may see; nil with all means every agent.
	agents []string
	all    bool
}

func callers() []caller {
	return []caller{
		{name: "none"},
		{name: "viewer", subject: policy.Subject{Role: policy.Viewer, Agents: []string{"a1"}},
			perms: finalTable[policy.Viewer], agents: []string{"a1"}},
		{name: "operator", subject: policy.Subject{Role: policy.Operator, Agents: []string{"a1"}, Grants: []string{policy.LogsExport}},
			perms: append(slices.Clone(finalTable[policy.Operator]), policy.LogsExport), agents: []string{"a1"}},
		{name: "admin", subject: policy.Subject{Role: policy.Admin}, perms: finalTable[policy.Admin], all: true},
		{name: "token", subject: policy.Subject{Role: policy.Operator, Agents: []string{"a1"},
			Scopes: []string{policy.LogsRead, policy.AgentsRead, policy.UsersWrite}},
			perms: []string{policy.LogsRead, policy.AgentsRead}, agents: []string{"a1"}},
	}
}

// headerAuth signs in the caller named in a test header.
type headerAuth struct{}

func (headerAuth) Authenticate(r *http.Request) (auth.Principal, error) {
	name := r.Header.Get("X-Test-Caller")
	if name == "" || name == "none" {
		return auth.Principal{}, auth.ErrUnauthenticated
	}
	return auth.Principal{ID: name}, nil
}

// staticSource answers each caller's subject by name.
type staticSource map[string]policy.Subject

func (s staticSource) Subject(_ context.Context, p auth.Principal) (policy.Subject, error) {
	return s[p.ID], nil
}

// okStream answers 200 to every stream it is given.
type okStream struct{}

func (okStream) StreamAgentLogs(w http.ResponseWriter, _ *http.Request, _ gen.AgentIdPath, _ gen.StreamAgentLogsParams) {
	w.WriteHeader(http.StatusOK)
}

var pathParam = regexp.MustCompile(`\{[A-Za-z]+\}`)

// TestRoleActionAgentMatrix sends every operation of the contract, for
// every caller, to an assigned and an unassigned agent, through the real
// API router and its authorization, the log stream included.
func TestRoleActionAgentMatrix(t *testing.T) {
	src := staticSource{}
	for _, c := range callers() {
		src[c.name] = c.subject
	}
	api := httpapi.NewHandler(httpapi.Options{
		MaxBodyBytes: 1 << 20, Auth: headerAuth{}, Policy: src, Stream: okStream{},
	})
	rows := 0
	for _, pattern := range policy.Patterns() {
		route, _ := policy.Lookup(pattern)
		method, tmpl, _ := strings.Cut(pattern, " ")
		for _, c := range callers() {
			for _, agentID := range []string{"a1", "a2"} {
				rows++
				path := strings.ReplaceAll(tmpl, "{agentId}", agentID)
				path = pathParam.ReplaceAllString(path, "x1")
				req := httptest.NewRequest(method, path, strings.NewReader("{}"))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Test-Caller", c.name)
				w := httptest.NewRecorder()
				api.ServeHTTP(w, req)

				var want string
				switch {
				case route.Public():
					want = "served"
				case c.name == "none":
					want = "401"
				case !slices.Contains(c.perms, route.Permission):
					want = "403"
				case route.Agents == policy.AgentsPath && !c.all && !slices.Contains(c.agents, agentID):
					want = "403"
				default:
					want = "served"
				}
				got := "served"
				switch w.Code {
				case http.StatusUnauthorized:
					got = "401"
				case http.StatusForbidden:
					var e gen.Error
					_ = json.Unmarshal(w.Body.Bytes(), &e)
					if e.Error != "forbidden" {
						t.Errorf("%s as %s on %s: 403 with code %q", pattern, c.name, agentID, e.Error)
					}
					got = "403"
				}
				if got != want {
					t.Errorf("%s as %s on %s = %d (%s), want %s: %s", pattern, c.name, agentID, w.Code, got, want, w.Body)
				}
				if !route.Public() && c.name != "none" && w.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("%s as %s: Cache-Control %q, want no-store", pattern, c.name, w.Header().Get("Cache-Control"))
				}
			}
		}
	}
	if want := len(policy.Patterns()) * len(callers()) * 2; rows != want || rows < 500 {
		t.Fatalf("matrix ran %d rows, want %d", rows, want)
	}
	t.Logf("matrix rows: %d (%d operations x %d callers x 2 agents)", rows, len(policy.Patterns()), len(callers()))
}

// TestEveryRouteDeclaresPermission: every operation the server registers
// has a permission, and the process refuses to start when one is missing.
func TestEveryRouteDeclaresPermission(t *testing.T) {
	if err := httpapi.CheckRoutes(); err != nil {
		t.Fatal(err)
	}
	var public []string
	for _, p := range policy.Patterns() {
		if r, _ := policy.Lookup(p); r.Public() {
			public = append(public, p)
		}
	}
	wantPublic := []string{
		"GET /api/v1/auth/methods", "GET /api/v1/auth/oidc/callback", "GET /api/v1/auth/oidc/start",
		"GET /api/v1/health/live", "GET /api/v1/health/ready", "GET /api/v1/settings/client",
		"GET /api/v1/setup", "GET /api/v1/version", "POST /api/v1/auth/mobile/exchange", "POST /api/v1/sessions",
		// The second sign-in step: public, but it needs the challenge cookie
		// a right password set.
		"POST /api/v1/sessions/second-factor", "POST /api/v1/setup",
	}
	if !slices.Equal(public, wantPublic) {
		t.Fatalf("public operations = %v, want %v", public, wantPublic)
	}
}

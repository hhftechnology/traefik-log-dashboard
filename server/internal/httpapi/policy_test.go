package httpapi_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

func (x *site) user(t *testing.T, admin []*http.Cookie, id string) gen.User {
	t.Helper()
	w := x.do(t, http.MethodGet, "/api/v1/users/"+id, nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("get user = %d %s", w.Code, w.Body)
	}
	var u gen.User
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func (x *site) me(t *testing.T, cookies []*http.Cookie) gen.SessionUser {
	t.Helper()
	w := x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, cookies)
	if w.Code != http.StatusOK {
		t.Fatalf("current session = %d %s", w.Code, w.Body)
	}
	var s gen.Session
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || s.User == nil {
		t.Fatalf("current session = %s", w.Body)
	}
	return *s.User
}

func (x *site) patchUser(t *testing.T, admin []*http.Cookie, id string, body map[string]any) *gen.User {
	t.Helper()
	w := x.do(t, http.MethodPatch, "/api/v1/users/"+id, body, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH %v = %d %s", body, w.Code, w.Body)
	}
	var u gen.User
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return &u
}

var viewerPermissions = []string{"account:read", "account:write", "agents:read", "alerts:read", "geography:read",
	"logs:read", "metrics:read", "system:read"}

// TestNewUserHasNoAgentAccess: a user an administrator creates is a viewer
// with no agents and no grants, and is refused every agent's data.
func TestNewUserHasNoAgentAccess(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	if u.Role != "viewer" || u.AgentAccess.All || len(u.AgentAccess.AgentIds) != 0 || len(u.Grants) != 0 {
		t.Fatalf("new user = %+v", u)
	}
	viewer := x.signIn(t, userName, userPassword)
	if me := x.me(t, viewer); !slices.Equal(me.Permissions, viewerPermissions) || me.AgentAccess.All || len(me.AgentAccess.AgentIds) != 0 {
		t.Fatalf("new user's session = %+v", me)
	}
	for _, path := range []string{"/api/v1/agents/a1", "/api/v1/agents/a1/logs/stream", "/api/v1/agents/a1/logs/access"} {
		if got := status(t, x, http.MethodGet, path, viewer); got != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, got)
		}
	}
	// The administrator holds every permission but the explicit grants,
	// and sees every agent.
	me := x.me(t, admin)
	if !me.AgentAccess.All || slices.Contains(me.Permissions, "logs:export") || !slices.Contains(me.Permissions, "users:write") {
		t.Fatalf("administrator's session = %+v", me)
	}
}

// TestRoleChangeAppliesNextRequest: a change of agents or grants applies to
// the user's very next request, without signing in again; a change of role
// ends the user's sessions, and the next sign-in holds the new role.
func TestRoleChangeAppliesNextRequest(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)

	if got := status(t, x, http.MethodGet, "/api/v1/agents/a1", viewer); got != http.StatusForbidden {
		t.Fatalf("before the grant = %d, want 403", got)
	}
	got := x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})
	if !slices.Equal(got.AgentAccess.AgentIds, []string{"a1"}) {
		t.Fatalf("access after PATCH = %+v", got.AgentAccess)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/agents/a1", viewer); got == http.StatusForbidden || got == http.StatusUnauthorized {
		t.Fatalf("after the grant = %d, want the operation to be reached", got)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/agents/a2", viewer); got != http.StatusForbidden {
		t.Fatalf("an unassigned agent = %d, want 403", got)
	}
	// Taking the agent away applies at once too.
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{}}})
	if got := status(t, x, http.MethodGet, "/api/v1/agents/a1", viewer); got != http.StatusForbidden {
		t.Fatalf("after removal = %d, want 403", got)
	}

	// Promotion: the old session ends; the new one is an operator.
	if got := status(t, x, http.MethodGet, "/api/v1/notifications/destinations", viewer); got != http.StatusForbidden {
		t.Fatalf("viewer reads destinations: %d", got)
	}
	x.patchUser(t, admin, u.Id, map[string]any{"role": "operator"})
	if got := status(t, x, http.MethodGet, "/api/v1/sessions/current", viewer); got != http.StatusUnauthorized {
		t.Fatalf("session after a role change = %d, want 401", got)
	}
	operator := x.signIn(t, userName, userPassword)
	if got := status(t, x, http.MethodGet, "/api/v1/notifications/destinations", operator); got == http.StatusForbidden {
		t.Fatal("an operator is refused notification destinations")
	}
	if me := x.me(t, operator); me.Role != "operator" || !slices.Contains(me.Permissions, "alerts:write") {
		t.Fatalf("operator's session = %+v", me)
	}
}

// TestGrantsAndAgentAccessRoundTrip: an administrator gives a user agents
// and grants, reads them back, and changes one without the other.
func TestGrantsAndAgentAccessRoundTrip(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodPost, "/api/v1/users", map[string]any{
		"username": userName, "role": "viewer", "password": userPassword,
		"agentAccess": map[string]any{"all": false, "agentIds": []string{"a2", "a1"}},
		"grants":      []string{"logs:export"},
	}, admin)
	if w.Code != http.StatusCreated {
		t.Fatalf("create with access = %d %s", w.Code, w.Body)
	}
	var u gen.User
	_ = json.Unmarshal(w.Body.Bytes(), &u)
	if !slices.Equal(u.AgentAccess.AgentIds, []string{"a1", "a2"}) || !slices.Equal(u.Grants, []string{"logs:export"}) {
		t.Fatalf("created user = %+v", u)
	}
	viewer := x.signIn(t, userName, userPassword)
	if me := x.me(t, viewer); !slices.Contains(me.Permissions, "logs:export") || slices.Contains(me.Permissions, "logs:read-sensitive") {
		t.Fatalf("permissions with an export grant = %v", me.Permissions)
	}
	// Grants alone keep the agents; agents alone keep the grants.
	x.patchUser(t, admin, u.Id, map[string]any{"grants": []string{"logs:read-sensitive"}})
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": true, "agentIds": []string{}}})
	got := x.user(t, admin, u.Id)
	if !got.AgentAccess.All || len(got.AgentAccess.AgentIds) != 0 || !slices.Equal(got.Grants, []string{"logs:read-sensitive"}) {
		t.Fatalf("after two changes = %+v %v", got.AgentAccess, got.Grants)
	}
	for _, body := range []map[string]any{
		{"grants": []string{"logs:raw"}},
		{"grants": []string{"*"}},
		{"agentAccess": map[string]any{"all": false, "agentIds": []string{"*"}}},
	} {
		if w := x.do(t, http.MethodPatch, "/api/v1/users/"+u.Id, body, admin); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("PATCH %v = %d %s, want 422", body, w.Code, w.Body)
		}
	}
	if got := x.user(t, admin, u.Id); !got.AgentAccess.All || !slices.Equal(got.Grants, []string{"logs:read-sensitive"}) {
		t.Fatalf("refused changes altered the user: %+v %v", got.AgentAccess, got.Grants)
	}
	// Only administrators change access.
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+u.Id, map[string]any{"grants": []string{"users:write"}}, viewer); w.Code != http.StatusForbidden {
		t.Fatalf("a viewer granting itself = %d, want 403", w.Code)
	}

	var roles gen.RoleList
	w = x.do(t, http.MethodGet, "/api/v1/roles", nil, admin)
	if err := json.Unmarshal(w.Body.Bytes(), &roles); err != nil || w.Code != http.StatusOK || len(roles.Items) != 3 ||
		roles.Items[0].Name != "viewer" || !slices.Equal(roles.Items[0].Permissions, viewerPermissions) {
		t.Fatalf("roles = %d %s", w.Code, w.Body)
	}
	if got := status(t, x, http.MethodGet, "/api/v1/roles", viewer); got != http.StatusForbidden {
		t.Fatalf("a viewer lists roles: %d", got)
	}
}

// TestCannotRemoveLastAdmin: the last enabled administrator can't be
// demoted, disabled or deleted; with a second one, it can.
func TestCannotRemoveLastAdmin(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	me := x.me(t, admin)
	for _, body := range []map[string]any{{"role": "operator"}, {"role": "viewer"}, {"disabled": true}} {
		if w := x.do(t, http.MethodPatch, "/api/v1/users/"+me.Id, body, admin); w.Code != http.StatusConflict {
			t.Fatalf("PATCH the last admin %v = %d, want 409", body, w.Code)
		}
	}
	if got := status(t, x, http.MethodDelete, "/api/v1/users/"+me.Id, admin); got != http.StatusConflict {
		t.Fatalf("delete the last admin = %d, want 409", got)
	}
	second := x.createUser(t, admin, userName, userPassword)
	x.patchUser(t, admin, second.Id, map[string]any{"role": "admin"})
	if got := status(t, x, http.MethodDelete, "/api/v1/users/"+me.Id, admin); got != http.StatusNoContent {
		t.Fatalf("delete one of two admins = %d, want 204", got)
	}
	next := x.signIn(t, userName, userPassword)
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+second.Id, map[string]any{"role": "viewer"}, next); w.Code != http.StatusConflict {
		t.Fatalf("demote the remaining admin = %d, want 409", w.Code)
	}
}

// TestForeignAgentIDDenied: an agent ID the caller may not see answers 403
// in every agent path, whether or not the agent exists.
func TestForeignAgentIDDenied(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})
	viewer := x.signIn(t, userName, userPassword)
	for _, path := range []string{
		"/api/v1/agents/a2", "/api/v1/agents/a2/health", "/api/v1/agents/a2/system",
		"/api/v1/agents/a2/logs/access", "/api/v1/agents/a2/logs/error", "/api/v1/agents/a2/logs/stream",
		"/api/v1/agents/no-such-agent", "/api/v1/agents/a1/logs/access/r1", "/api/v1/agents/a1/logs/access/export",
	} {
		w := x.do(t, http.MethodGet, path, nil, viewer)
		if w.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, w.Code)
		}
	}
}

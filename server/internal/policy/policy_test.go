package policy_test

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy/routegen"
)

// finalTable is the permission table T09.6 confirms, written out by hand so
// a change in the contract or the code shows up here as a failure.
var finalTable = map[string][]string{
	policy.Viewer: {"account:read", "account:write", "agents:read", "alerts:read", "geography:read",
		"logs:read", "metrics:read", "system:read"},
	policy.Operator: {"account:read", "account:write", "agents:read", "alerts:read", "alerts:write",
		"geography:read", "logs:read", "metrics:read", "notifications:read", "system:read"},
	policy.Admin: {"account:read", "account:write", "agents:read", "agents:write", "alerts:read",
		"alerts:write", "audit:read", "geography:read", "log-files:read", "logs:read", "metrics:read", "notifications:read",
		"notifications:write", "settings:read", "settings:write", "system:read", "users:read", "users:write"},
}

func TestFinalPermissionTable(t *testing.T) {
	for role, want := range finalTable {
		if got := policy.RolePermissions(role); !slices.Equal(got, want) {
			t.Errorf("%s holds %v, want %v", role, got, want)
		}
		if policy.RoleDescription(role) == "" {
			t.Errorf("%s has no description", role)
		}
	}
	if !slices.Equal(policy.Roles(), []string{policy.Viewer, policy.Operator, policy.Admin}) {
		t.Errorf("roles = %v", policy.Roles())
	}
}

// TestRouteTableMatchesContract regenerates the route table from
// api/openapi.yaml and compares it with the one compiled in, so the
// permission names in code are the contract's.
func TestRouteTableMatchesContract(t *testing.T) {
	spec, err := os.ReadFile("../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := routegen.Generate(spec)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("routes_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("routes_gen.go is out of date: run go generate ./internal/policy")
	}
}

// TestPermissionNamesMatchContract: the named constants are exactly the
// contract's permissions, and every route names one of them or public.
func TestPermissionNamesMatchContract(t *testing.T) {
	consts := []string{
		policy.AccountRead, policy.AccountWrite, policy.UsersRead, policy.UsersWrite, policy.AgentsRead,
		policy.AgentsWrite, policy.LogsRead, policy.LogsReadSensitive, policy.LogsExport, policy.LogFilesRead,
		policy.MetricsRead, policy.GeographyRead, policy.AlertsRead, policy.AlertsWrite, policy.NotificationsRead,
		policy.NotificationsWrite, policy.SettingsRead, policy.SettingsWrite, policy.SystemRead, policy.AuditRead,
	}
	slices.Sort(consts)
	if got := policy.AllPermissions(); !slices.Equal(got, consts) {
		t.Fatalf("contract permissions %v, constants %v", got, consts)
	}
	used := map[string]bool{}
	for _, p := range policy.Patterns() {
		r, _ := policy.Lookup(p)
		if !r.Public() && !policy.Known(r.Permission) {
			t.Errorf("%s names %q", p, r.Permission)
		}
		used[r.Permission] = true
	}
	for _, p := range consts {
		if !used[p] {
			t.Errorf("no operation needs %s", p)
		}
	}
}

func TestUnknownRoleOrPermissionDenied(t *testing.T) {
	for _, s := range []policy.Subject{
		{},
		{Role: "root", AllAgents: true, Grants: []string{"users:write"}},
		{Role: "Admin"},
	} {
		if len(s.Permissions()) != 0 || s.SeesAgent("a1") || policy.Can(s, policy.AccountRead, "") {
			t.Errorf("subject %+v holds something", s)
		}
	}
	admin := policy.Subject{Role: policy.Admin}
	for _, perm := range []string{"", "users:delete", "logs:raw", "*"} {
		if policy.Can(admin, perm, "") || admin.Has(perm) {
			t.Errorf("admin holds unknown permission %q", perm)
		}
	}
	if !policy.Can(policy.Subject{}, policy.Public, "") {
		t.Error("a public operation is refused")
	}
}

func TestNewUserHasNoAgentAccess(t *testing.T) {
	viewer := policy.Subject{Role: policy.Viewer}
	if viewer.SeesAgent("a1") || viewer.SeesEveryAgent() || policy.Can(viewer, policy.LogsRead, "a1") {
		t.Fatal("a new viewer sees an agent")
	}
	if !policy.Can(viewer, policy.AccountRead, "") {
		t.Fatal("a new viewer can't read its own account")
	}
	if _, err := policy.AllowedAgents(viewer, policy.MetricsRead, nil, []string{"a1", "a2"}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("combined read with no agents = %v, want ErrDenied", err)
	}
	admin := policy.Subject{Role: policy.Admin}
	if !admin.SeesAgent("any-agent") || !admin.SeesEveryAgent() {
		t.Fatal("an administrator doesn't see every agent")
	}
	if (policy.Subject{Role: policy.Viewer, AllAgents: true}).SeesAgent("") {
		t.Fatal("an empty agent ID is seen")
	}
}

func TestRawAndExportNeedExplicitGrant(t *testing.T) {
	for _, role := range policy.Roles() {
		s := policy.Subject{Role: role, AllAgents: true}
		for _, perm := range []string{policy.LogsReadSensitive, policy.LogsExport} {
			if s.Has(perm) {
				t.Errorf("%s holds %s without a grant", role, perm)
			}
			s.Grants = []string{perm}
			if !policy.Can(s, perm, "a1") {
				t.Errorf("%s with a %s grant can't use it", role, perm)
			}
			s.Grants = nil
		}
	}
	// A grant does not widen the agents.
	s := policy.Subject{Role: policy.Viewer, Agents: []string{"a1"}, Grants: []string{policy.LogsExport}}
	if policy.Can(s, policy.LogsExport, "a2") {
		t.Error("an export grant reaches an unassigned agent")
	}
}

func TestTokenScopeNarrowerThanRole(t *testing.T) {
	token := policy.Subject{Role: policy.Admin, Scopes: []string{policy.LogsRead, policy.UsersWrite}}
	if !policy.Can(token, policy.LogsRead, "a1") || !policy.Can(token, policy.UsersWrite, "") {
		t.Fatal("a scoped token lost what its scopes and role hold")
	}
	if policy.Can(token, policy.SettingsWrite, "") || policy.Can(token, policy.AgentsRead, "a1") {
		t.Fatal("a token holds a permission outside its scopes")
	}
	// Scopes never add what the user lacks.
	viewer := policy.Subject{Role: policy.Viewer, Agents: []string{"a1"}, Scopes: []string{policy.UsersWrite, policy.LogsRead}}
	if policy.Can(viewer, policy.UsersWrite, "") || !slices.Equal(viewer.Permissions(), []string{policy.LogsRead}) {
		t.Fatalf("viewer token permissions = %v", viewer.Permissions())
	}
	if (policy.Subject{Role: policy.Admin, Scopes: []string{}}).Has(policy.AccountRead) {
		t.Fatal("an empty scope list holds something")
	}
}

// TestCombinedMetricsCountOnlyAllowedAgents: a combined read counts only
// the agents the caller may see, refuses a request that names any other,
// and never returns an empty success.
func TestCombinedMetricsCountOnlyAllowedAgents(t *testing.T) {
	records := map[string]int{"a1": 7, "a2": 1000}
	known := []string{"a1", "a2"}
	total := func(s policy.Subject, requested []string) (int, error) {
		ids, err := policy.AllowedAgents(s, policy.MetricsRead, requested, known)
		if err != nil {
			return 0, err
		}
		n := 0
		for _, id := range ids {
			n += records[id]
		}
		return n, nil
	}
	viewer := policy.Subject{Role: policy.Viewer, Agents: []string{"a1"}}
	if n, err := total(viewer, nil); err != nil || n != 7 {
		t.Fatalf("viewer's total of every visible agent = %d, %v; want 7", n, err)
	}
	if n, err := total(viewer, []string{"a1", "a1"}); err != nil || n != 7 {
		t.Fatalf("viewer's total of a1 = %d, %v; want 7", n, err)
	}
	if _, err := total(viewer, []string{"a1", "a2"}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("naming a denied agent = %v, want ErrDenied, not a partial total", err)
	}
	if _, err := total(policy.Subject{Role: policy.Viewer, Agents: []string{"a3"}}, nil); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("no visible agent = %v, want ErrDenied", err)
	}
	if n, err := total(policy.Subject{Role: policy.Admin}, nil); err != nil || n != 1007 {
		t.Fatalf("admin total = %d, %v; want 1007", n, err)
	}
	if _, err := total(policy.Subject{Role: policy.Admin, Scopes: []string{policy.LogsRead}}, nil); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("a token without metrics:read = %v, want ErrDenied", err)
	}
}

func TestForeignAgentIDsInRequestDenied(t *testing.T) {
	viewer := policy.Subject{Role: policy.Viewer, Agents: []string{"a1"}}
	for _, ids := range [][]string{{"a2"}, {"a1", "a2"}, {"a2", "a1"}, {"*"}, {""}} {
		if _, err := policy.AllowedAgents(viewer, policy.LogsRead, ids, []string{"a1", "a2"}); !errors.Is(err, policy.ErrDenied) {
			t.Errorf("request naming %v = %v, want ErrDenied", ids, err)
		}
	}
}

func TestChangesWakeWatchers(t *testing.T) {
	c := policy.NewChanges()
	w1, w2, other := c.Watch("u1"), c.Watch("u1"), c.Watch("u2")
	c.Changed("u1")
	c.Changed("nobody")
	for _, w := range []<-chan struct{}{w1, w2} {
		select {
		case <-w:
		case <-time.After(time.Second):
			t.Fatal("a watcher of u1 was not woken")
		}
	}
	select {
	case <-other:
		t.Fatal("a watcher of u2 was woken")
	default:
	}
	next := c.Watch("u1")
	select {
	case <-next:
		t.Fatal("a new watch is already closed")
	default:
	}
}

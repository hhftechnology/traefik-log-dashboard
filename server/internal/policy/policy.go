// Package policy decides what a caller may do: which permissions its role,
// its grants and its credential give it, and which agents it may touch.
// Every API operation names one permission in the contract (x-permission)
// and says how its agents are checked (x-agent-authorization); the route
// table in routes_gen.go is generated from the contract, so code and
// contract name the same permissions.
//
// The decisions are pure functions of a Subject. Unknown roles and unknown
// permissions are denied.
package policy

//go:generate go run ../tools/permtable -spec ../../../api/openapi.yaml -out routes_gen.go

import (
	"context"
	"errors"
	"slices"
)

// Public marks an operation served to anyone: probes, the version, client
// settings, setup and sign-in.
const Public = "public"

// Roles. New users, created by an administrator or on first single sign-on,
// start as Viewer with no agents and no grants.
const (
	Viewer   = "viewer"
	Operator = "operator"
	Admin    = "admin"
)

// Permissions of the contract, by name.
const (
	AccountRead        = "account:read"
	AccountWrite       = "account:write"
	UsersRead          = "users:read"
	UsersWrite         = "users:write"
	AgentsRead         = "agents:read"
	AgentsWrite        = "agents:write"
	LogsRead           = "logs:read"
	LogsReadSensitive  = "logs:read-sensitive"
	LogsExport         = "logs:export"
	LogFilesRead       = "log-files:read"
	MetricsRead        = "metrics:read"
	GeographyRead      = "geography:read"
	AlertsRead         = "alerts:read"
	AlertsWrite        = "alerts:write"
	NotificationsRead  = "notifications:read"
	NotificationsWrite = "notifications:write"
	SettingsRead       = "settings:read"
	SettingsWrite      = "settings:write"
	SystemRead         = "system:read"
	AuditRead          = "audit:read"
)

// AgentCheck says how an operation's agents are authorized.
type AgentCheck string

// The values of x-agent-authorization.
const (
	// AgentsNone: the operation touches no agent's data.
	AgentsNone AgentCheck = "none"
	// AgentsPath: the agent in the path, checked before the handler runs.
	AgentsPath AgentCheck = "path"
	// AgentsEach: every agent the request names, checked by the handler
	// with AllowedAgents before anything is read or aggregated.
	AgentsEach AgentCheck = "each"
	// AgentsFilter: the handler leaves out agents the caller may not see.
	AgentsFilter AgentCheck = "filter"
)

// Route is one operation of the contract.
type Route struct {
	OperationID string
	Permission  string
	Agents      AgentCheck
}

// Public reports whether the route is served without a credential.
func (r Route) Public() bool { return r.Permission == Public }

// Lookup returns the route of a pattern as the generated server registers
// it, such as "GET /api/v1/agents/{agentId}".
func Lookup(pattern string) (Route, bool) {
	r, ok := routes[pattern]
	return r, ok
}

// Patterns returns every route pattern, sorted.
func Patterns() []string {
	out := make([]string, 0, len(routes))
	for p := range routes {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// roleDescriptions say what each role is for. Their permissions come from
// the contract.
var roleDescriptions = map[string]string{
	Viewer:   "Reads the agents assigned to it: logs without sensitive details, summaries, locations and alerts.",
	Operator: "A viewer that also manages alert rules and reads notification destinations.",
	Admin:    "Manages users, agents, notifications and settings, and sees every agent.",
}

// Roles returns the role names, least privileged first.
func Roles() []string { return []string{Viewer, Operator, Admin} }

// RoleDescription says what a role is for; "" for an unknown role.
func RoleDescription(role string) string { return roleDescriptions[role] }

func knownRole(role string) bool {
	_, ok := roleDescriptions[role]
	return ok
}

// Known reports whether perm is a permission of the contract.
func Known(perm string) bool {
	_, ok := contractRoles[perm]
	return ok
}

// AllPermissions returns every permission of the contract, sorted.
func AllPermissions() []string {
	out := make([]string, 0, len(contractRoles))
	for p := range contractRoles {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// RolePermissions returns the permissions a role holds, sorted. An unknown
// role holds none.
func RolePermissions(role string) []string {
	out := []string{}
	if !knownRole(role) {
		return out
	}
	for p, roles := range contractRoles {
		if slices.Contains(roles, role) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// Subject is everything a decision depends on.
type Subject struct {
	// Role is the user's role; "" or an unknown role holds nothing.
	Role string
	// Grants are permissions an administrator gave the user beyond the
	// role, such as logs:export.
	Grants []string
	// AllAgents is true when the user may see every agent, including
	// agents added later. Administrators always may.
	AllAgents bool
	// Agents are the agents the user may see when AllAgents is false.
	Agents []string
	// Scopes narrow the credential: an API token holds only the
	// permissions in both its scopes and its user's. Nil means the
	// credential is not narrowed, as for a session.
	Scopes []string
	// AgentLimit narrows the credential's agents: an API token limited
	// to agents sees only those of them its user may see. Nil means no
	// limit.
	AgentLimit []string
}

// Has reports whether the subject holds perm: from its role or a grant,
// and within its scopes. A subject with an unknown role holds nothing,
// grants included.
func (s Subject) Has(perm string) bool {
	switch {
	case !Known(perm), !knownRole(s.Role):
		return false
	case s.Scopes != nil && !slices.Contains(s.Scopes, perm):
		return false
	}
	return slices.Contains(s.Grants, perm) || slices.Contains(contractRoles[perm], s.Role)
}

// Permissions returns every permission the subject holds, sorted.
func (s Subject) Permissions() []string {
	out := []string{}
	for _, p := range AllPermissions() {
		if s.Has(p) {
			out = append(out, p)
		}
	}
	return out
}

// SeesEveryAgent reports whether the subject may see every agent.
func (s Subject) SeesEveryAgent() bool {
	if s.AgentLimit != nil {
		return false
	}
	return s.Role == Admin || (s.AllAgents && knownRole(s.Role))
}

// SeesAgent reports whether the subject may see the agent's data at all.
func (s Subject) SeesAgent(agentID string) bool {
	if agentID == "" || !knownRole(s.Role) {
		return false
	}
	if s.AgentLimit != nil {
		if !slices.Contains(s.AgentLimit, agentID) {
			return false
		}
		user := s
		user.AgentLimit = nil
		return user.SeesAgent(agentID)
	}
	return s.SeesEveryAgent() || slices.Contains(s.Agents, agentID)
}

// Can reports whether the subject may perform an action that needs perm.
// When agentID is not empty the action touches that agent, and the
// subject must also be allowed to see it.
func Can(s Subject, perm, agentID string) bool {
	if perm == Public {
		return true
	}
	if !s.Has(perm) {
		return false
	}
	return agentID == "" || s.SeesAgent(agentID)
}

// ErrDenied means the caller may not do what it asked.
var ErrDenied = errors.New("policy: denied")

// AllowedAgents returns the agents a request that combines several agents
// may read. requested is the caller's own list. Every agent it names must
// be allowed: a denied one fails the whole request, so no result silently
// leaves it out. When requested is empty the request means every agent the
// caller may see, and the result is known cut to those. An empty result is
// ErrDenied too, never an empty success.
func AllowedAgents(s Subject, perm string, requested, known []string) ([]string, error) {
	if !s.Has(perm) {
		return nil, ErrDenied
	}
	var out []string
	if len(requested) > 0 {
		for _, id := range requested {
			if !s.SeesAgent(id) {
				return nil, ErrDenied
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out, nil
	}
	for _, id := range known {
		if s.SeesAgent(id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, ErrDenied
	}
	return out, nil
}

type subjectKey struct{}

// NewContext returns ctx carrying the subject the authorization middleware
// decided on, for handlers that check agents themselves.
func NewContext(ctx context.Context, s Subject) context.Context {
	return context.WithValue(ctx, subjectKey{}, s)
}

// FromContext returns the subject NewContext stored, and false when there
// is none.
func FromContext(ctx context.Context) (Subject, bool) {
	s, ok := ctx.Value(subjectKey{}).(Subject)
	return s, ok
}

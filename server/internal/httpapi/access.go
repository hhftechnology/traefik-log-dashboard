package httpapi

import (
	"net/http"
	"slices"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// accessRule is the refusal for agent access or grants outside the
// contract.
const accessRule = "Grants must be permissions the contract defines, and agentIds at most 1000 agent IDs."

// accessFromBody applies a create or update body's agentAccess and grants
// to cur. A field the body leaves out keeps cur's value. The result is
// sorted and checked; the second value names a field that is not valid,
// or is "".
func accessFromBody(cur store.UserAccess, agents *gen.AgentAccess, grants *[]gen.Permission) (store.UserAccess, string) {
	out := store.UserAccess{AllAgents: cur.AllAgents, AgentIDs: slices.Clone(cur.AgentIDs), Grants: slices.Clone(cur.Grants)}
	if agents != nil {
		out.AllAgents = agents.All
		out.AgentIDs = nil
		if !agents.All {
			out.AgentIDs = slices.Clone(agents.AgentIds)
		}
	}
	if grants != nil {
		out.Grants = make([]string, 0, len(*grants))
		for _, g := range *grants {
			if !policy.Known(g) {
				return store.UserAccess{}, "grants"
			}
			out.Grants = append(out.Grants, g)
		}
	}
	out, err := store.NormalizeAccess(out)
	if err != nil {
		return store.UserAccess{}, "agentAccess"
	}
	return out, ""
}

// subjectOf is what the policy decides on for a stored user.
func subjectOf(u store.User, a store.UserAccess) policy.Subject {
	return policy.Subject{Role: u.Role, Grants: a.Grants, AllAgents: a.AllAgents, Agents: a.AgentIDs}
}

// agentAccessJSON is the user's effective agent access: administrators
// always see every agent.
func agentAccessJSON(u store.User, a store.UserAccess) gen.AgentAccess {
	s := subjectOf(u, a)
	if s.SeesEveryAgent() {
		return gen.AgentAccess{All: true, AgentIds: []gen.Id{}}
	}
	ids := slices.Clone(a.AgentIDs)
	if ids == nil {
		ids = []gen.Id{}
	}
	return gen.AgentAccess{All: false, AgentIds: ids}
}

func permissionsJSON(perms []string) []gen.Permission {
	if perms == nil {
		return []gen.Permission{}
	}
	return slices.Clone(perms)
}

// callerID names who made a change, for the grant rows.
func callerID(r *http.Request) string {
	p, _ := auth.FromContext(r.Context())
	return p.ID
}

// changed tells open streams of the user to re-check it.
func (h accountHandlers) changed(userID string) {
	if h.changes != nil {
		h.changes.Changed(userID)
	}
}

// listRoles serves GET /roles from the policy, which follows the contract.
func listRoles(w http.ResponseWriter, _ *http.Request) {
	out := gen.RoleList{}
	for _, role := range policy.Roles() {
		out.Items = append(out.Items, struct {
			Description string           `json:"description"`
			Name        gen.Role         `json:"name"`
			Permissions []gen.Permission `json:"permissions"`
		}{Description: policy.RoleDescription(role), Name: gen.Role(role), Permissions: policy.RolePermissions(role)})
	}
	writeJSON(w, http.StatusOK, out)
}

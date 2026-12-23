package store

import (
	"context"
	"slices"
	"time"
)

// UserAccess is what an administrator gives a user beyond the role: the
// agents it may see and permissions granted on top of the role's.
type UserAccess struct {
	// AllAgents is true when the user may see every agent, including
	// agents added later; AgentIDs is then empty.
	AllAgents bool
	// AgentIDs are the agents the user may see, sorted.
	AgentIDs []string
	// Grants are permissions such as logs:export, sorted.
	Grants []string
}

// Limits of a UserAccess, as the contract sets them.
const (
	MaxAccessAgents = 1000
	MaxAccessGrants = 64
)

// Access stores each user's agents and grants. A new user has none.
// Deleting the user deletes them; deleting an agent removes it from
// every user's list.
type Access interface {
	// Get returns the user's access; ErrNotFound when there is no such user.
	Get(ctx context.Context, userID string) (UserAccess, error)
	// Set replaces the user's access in one transaction, recording who
	// granted it and when. It returns ErrNotFound when there is no such
	// user and ErrInvalid for a value outside the contract.
	Set(ctx context.Context, userID string, a UserAccess, grantedBy string, at time.Time) error
}

// NormalizeAccess checks a and returns it with sorted, distinct lists.
func NormalizeAccess(a UserAccess) (UserAccess, error) {
	out := UserAccess{AllAgents: a.AllAgents, AgentIDs: []string{}, Grants: []string{}}
	if !a.AllAgents {
		for _, id := range a.AgentIDs {
			if !validResourceID(id) {
				return UserAccess{}, invalid("agent ID %q is not an ID", id)
			}
			out.AgentIDs = append(out.AgentIDs, id)
		}
	}
	for _, g := range a.Grants {
		if !validPermission(g) {
			return UserAccess{}, invalid("grant %q is not a permission", g)
		}
		out.Grants = append(out.Grants, g)
	}
	slices.Sort(out.AgentIDs)
	out.AgentIDs = slices.Compact(out.AgentIDs)
	slices.Sort(out.Grants)
	out.Grants = slices.Compact(out.Grants)
	if len(out.AgentIDs) > MaxAccessAgents || len(out.Grants) > MaxAccessGrants {
		return UserAccess{}, invalid("at most %d agents and %d grants", MaxAccessAgents, MaxAccessGrants)
	}
	return out, nil
}

// validResourceID applies the contract's Id pattern,
// ^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$.
func validResourceID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '_' && c != '-')) {
			return false
		}
	}
	return true
}

// validPermission applies the contract's Permission pattern,
// ^[a-z][a-z-]*:[a-z][a-z-]*$, with a length bound.
func validPermission(p string) bool {
	if len(p) > 64 {
		return false
	}
	start := true
	colons := 0
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c >= 'a' && c <= 'z':
			start = false
		case c == '-' && !start:
		case c == ':' && !start && colons == 0:
			colons++
			start = true
		default:
			return false
		}
	}
	return colons == 1 && !start
}

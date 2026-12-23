package policy

import (
	"context"
	"errors"
	"sync"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Source turns an authenticated caller into the subject decisions are made
// on. It is asked on every request and when a stream re-checks, so a
// change of role or access applies from the next one.
type Source interface {
	Subject(ctx context.Context, p auth.Principal) (Subject, error)
}

// RoleOnly is a Source that knows the caller's role and credential scopes
// but no stored access: administrators see every agent, other users none.
// It serves tests of other behavior and a build with no store.
type RoleOnly struct{}

// Subject implements Source.
func (RoleOnly) Subject(_ context.Context, p auth.Principal) (Subject, error) {
	return Subject{Role: p.Role, Scopes: p.Scopes, AgentLimit: p.AgentIDs}, nil
}

// StoreSource reads each user's agents and grants from the store.
type StoreSource struct {
	Access store.Access
}

// Subject implements Source. A caller that is not a stored user, or a
// user deleted since it signed in, gets its role and nothing else.
func (s StoreSource) Subject(ctx context.Context, p auth.Principal) (Subject, error) {
	sub := Subject{Role: p.Role, Scopes: p.Scopes, AgentLimit: p.AgentIDs}
	if p.ID == "" || s.Access == nil {
		return sub, nil
	}
	a, err := s.Access.Get(ctx, p.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return Subject{}, nil
	case err != nil:
		return Subject{}, err
	}
	sub.Grants, sub.AllAgents, sub.Agents = a.Grants, a.AllAgents, a.AgentIDs
	return sub, nil
}

// Changes tells open streams that a user's access may have changed: a new
// role or access, a disabled or deleted account, or a revoked session.
// Watchers re-check their caller when told; it never says what changed,
// so a missed or extra signal costs one re-check, not a wrong answer.
type Changes struct {
	mu      sync.Mutex
	waiting map[string]chan struct{}
}

// NewChanges returns an empty notifier.
func NewChanges() *Changes {
	return &Changes{waiting: map[string]chan struct{}{}}
}

// Watch returns a channel closed at the user's next change.
func (c *Changes) Watch(userID string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.waiting[userID]
	if !ok {
		ch = make(chan struct{})
		c.waiting[userID] = ch
	}
	return ch
}

// Changed wakes every watcher of the user.
func (c *Changes) Changed(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.waiting[userID]; ok {
		close(ch)
		delete(c.waiting, userID)
	}
}

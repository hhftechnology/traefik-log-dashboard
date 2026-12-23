// Package auth is how request handlers learn who is calling. The session
// package authenticates signed-in users and the token package API tokens.
// A build with no sign-in method refuses every caller with DenyAll.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Principal is an authenticated caller.
type Principal struct {
	// ID names the caller in logs and audit records. It is never a secret.
	// For a signed-in user it is the user's ID.
	ID string
	// Username and Role are the signed-in user's; empty for other callers.
	Username string
	Role     string
	// SessionID is the public ID of the session the request came with;
	// empty when it came with another credential.
	SessionID string
	// TokenID is the public ID of the API token the request came with;
	// empty when it came with another credential.
	TokenID string
	// Scopes are, for a token, the permissions this request may use: the
	// token's scopes that its owner still holds. Nil for a session.
	Scopes []string
	// AgentIDs limits a token to these agents; nil means no limit beyond
	// its owner's.
	AgentIDs []string
}

// AllowsAgent reports whether the credential may reach the agent. It only
// applies a token's own agent limit; the owner's agent access is the role
// and permission work's (T09.6).
func (p Principal) AllowsAgent(id string) bool {
	if p.AgentIDs == nil {
		return true
	}
	for _, a := range p.AgentIDs {
		if a == id {
			return true
		}
	}
	return false
}

type principalKey struct{}

// NewContext returns ctx carrying p.
func NewContext(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// FromContext returns the principal the authentication middleware put in
// ctx, and false when there is none.
func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Authenticator decides who sent a request. It returns ErrUnauthenticated,
// or an error wrapping it, when the request carries no valid credential.
type Authenticator interface {
	Authenticate(r *http.Request) (Principal, error)
}

// ErrUnauthenticated means the request carries no valid credential.
var ErrUnauthenticated = errors.New("no valid credential")

// ErrCredentialConflict means the request carries two different API
// tokens, one in each header that may hold one.
var ErrCredentialConflict = fmt.Errorf("%w: two different tokens", ErrUnauthenticated)

// DenyAll refuses every request. It is the authenticator of a build with no
// sign-in method, so nothing is served without one.
type DenyAll struct{}

// Authenticate always fails.
func (DenyAll) Authenticate(*http.Request) (Principal, error) {
	return Principal{}, ErrUnauthenticated
}

// BearerToken returns the token of an "Authorization: Bearer <token>"
// header. The scheme is matched without case, as RFC 9110 asks.
func BearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

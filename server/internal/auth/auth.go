// Package auth is how request handlers learn who is calling. The session
// package authenticates signed-in users; API tokens come with a later
// packet. A build with no sign-in method refuses every caller with DenyAll.
package auth

import (
	"context"
	"errors"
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
	// Scopes narrow what the credential may do to the permissions listed,
	// within what the user holds. Nil means it is not narrowed, as for a
	// session; an API token sets its scopes.
	Scopes []string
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

// Package auth is how request handlers learn who is calling. The real sign-in
// methods (accounts and sessions, API tokens) come with the access packets;
// until then the release build refuses every caller with DenyAll.
package auth

import (
	"errors"
	"net/http"
	"strings"
)

// Principal is an authenticated caller.
type Principal struct {
	// ID names the caller in logs and audit records. It is never a secret.
	ID string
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

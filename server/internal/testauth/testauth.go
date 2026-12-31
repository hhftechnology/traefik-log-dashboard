//go:build testauth

// Package testauth is a disposable test identity for stream tests. It is
// compiled only with the testauth build tag, so a release build cannot
// contain it; TestReleaseBuildHasNoTestAuth checks that.
package testauth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
)

// PrincipalID names the test identity.
const PrincipalID = "test-identity"

// Authenticator accepts one random bearer token.
type Authenticator struct {
	token []byte
}

// New returns an authenticator and the only token it accepts, made of 32
// random bytes.
func New() (*Authenticator, string) {
	var b [32]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	token := hex.EncodeToString(b[:])
	return &Authenticator{token: []byte(token)}, token
}

// Authenticate accepts the token New returned, compared in constant time.
func (a *Authenticator) Authenticate(r *http.Request) (auth.Principal, error) {
	token, ok := auth.BearerToken(r)
	if !ok || subtle.ConstantTimeCompare([]byte(token), a.token) != 1 {
		return auth.Principal{}, auth.ErrUnauthenticated
	}
	// The test identity is an administrator: it reads every agent's
	// stream, which is all it exists for.
	return auth.Principal{ID: PrincipalID, Role: "admin"}, nil
}

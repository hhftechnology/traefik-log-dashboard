//go:build testauth

package testauth

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
)

func TestAuthenticator(t *testing.T) {
	a, token := New()
	if len(token) != 64 {
		t.Fatalf("token length %d, want 64", len(token))
	}
	_, other := New()
	if other == token {
		t.Fatal("two identities share a token")
	}
	for header, ok := range map[string]bool{
		"Bearer " + token: true,
		"Bearer " + other: false,
		"Basic " + token:  false,
		"":                false,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		p, err := a.Authenticate(r)
		if ok && (err != nil || p.ID != PrincipalID) {
			t.Errorf("valid token refused: %v", err)
		}
		if !ok && !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("header %.12q accepted", header)
		}
	}
}

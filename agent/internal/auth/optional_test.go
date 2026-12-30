package auth

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Optional answers everyone but gives scopes only to a valid credential.
func TestOptional(t *testing.T) {
	off, err := New(Options{Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	on := NewAuthenticator("synthetic-secret")
	for _, tc := range []struct {
		name    string
		a       *Authenticator
		headers map[string]string
		scoped  bool
	}{
		{"no credential", on, nil, false},
		{"valid", on, map[string]string{"Authorization": "Bearer synthetic-secret"}, true},
		{"wrong", on, map[string]string{"Authorization": "Bearer other"}, false},
		{"far too long", on, map[string]string{"Authorization": "Bearer " + strings.Repeat("x", MaxSecretBytes+1)}, false},
		{"authentication off", off, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			rec := do(t, tc.a.Optional(func(_ http.ResponseWriter, r *http.Request) {
				called = true
				for _, s := range AllScopes {
					if HasScope(r.Context(), s) != tc.scoped {
						t.Errorf("scope %s: %v, want %v", s, !tc.scoped, tc.scoped)
					}
				}
			}), tc.headers)
			if !called || rec.Code != http.StatusOK {
				t.Errorf("reached the handler: %v, status %d", called, rec.Code)
			}
		})
	}
}

func TestNewRefusesUnusableFiles(t *testing.T) {
	dir := t.TempDir()
	empty, bad := filepath.Join(dir, "empty"), filepath.Join(dir, "bad")
	if err := os.WriteFile(empty, []byte("# none\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("one-field-only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]Options{
		"directory": {TokensFile: dir}, "missing": {TokensFile: filepath.Join(dir, "none")},
		"no entry": {TokensFile: empty}, "bad line": {TokensFile: bad}, "off and a token": {Disabled: true, Token: "x"},
	} {
		if a, err := New(o); err == nil {
			t.Errorf("%s: %d credentials and no error", name, a.Count())
		}
	}
}

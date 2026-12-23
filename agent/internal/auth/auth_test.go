package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// okHandler is a trivial handler that writes 200 OK, used to verify that a
// request was allowed through the middleware.
var okHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
})

// Synthetic secrets only.
const (
	fullSecret = "synthetic-full-secret"
	readSecret = "synthetic-read-only-secret"
)

func do(t *testing.T, h http.HandlerFunc, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/logs/access", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type %q, want application/json", ct)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.Message == "" {
		t.Fatalf("body %q is not a typed error: %v", rec.Body.String(), err)
	}
	return b.Error
}

func writeCreds(t *testing.T, path string, lines ...string) {
	t.Helper()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// TestAgentRejectsWithoutCredential: v3 let every request through when no
// token was set. v4 refuses, and New refuses to build without a credential
// unless authentication is turned off on purpose.
func TestAgentRejectsWithoutCredential(t *testing.T) {
	a := NewAuthenticator("")
	rec := do(t, a.Require(ScopeRead, okHandler), nil)
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != CodeUnauthorized {
		t.Fatalf("no credential configured: status %d, want 401 unauthorized", rec.Code)
	}
	if _, err := New(Options{}); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("New with nothing configured: %v, want ErrNoCredential", err)
	}
	empty := filepath.Join(t.TempDir(), "tokens")
	writeCreds(t, empty, "# nothing yet")
	if _, err := New(Options{TokensFile: empty}); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("New with an empty file: %v, want ErrNoCredential", err)
	}
	if _, err := New(Options{TokensFile: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("New with a missing file started")
	}
	d, err := New(Options{Disabled: true})
	if err != nil || !d.Disabled() {
		t.Fatalf("explicit opt-out: %v", err)
	}
	if rec := do(t, d.Require(ScopeSystem, okHandler), nil); rec.Code != http.StatusOK {
		t.Fatalf("opt-out: status %d, want 200", rec.Code)
	}
	if _, err := New(Options{Disabled: true, Token: fullSecret}); err == nil {
		t.Fatal("opt-out together with a token was accepted")
	}
}

func TestMiddleware_MissingAuthHeader(t *testing.T) {
	rec := do(t, NewAuthenticator("secret-token").Require(ScopeRead, okHandler), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("401 without WWW-Authenticate")
	}
}

func TestMiddleware_InvalidFormat(t *testing.T) {
	// A Basic header belongs to a proxy and is never an agent credential,
	// even when it holds the right secret.
	rec := do(t, NewAuthenticator("secret-token").Require(ScopeRead, okHandler), map[string]string{"Authorization": "Basic secret-token"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestMiddleware_InvalidToken(t *testing.T) {
	rec := do(t, NewAuthenticator("correct-token").Require(ScopeRead, okHandler), map[string]string{"Authorization": "Bearer wrong-token"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestMiddleware_ValidToken(t *testing.T) {
	const token = "correct-token"
	a := NewAuthenticator(token)
	for _, scope := range AllScopes {
		for _, h := range []map[string]string{
			{"Authorization": "Bearer " + token},
			{"Authorization": "bearer " + token},
			{TokenHeader: token},
		} {
			if rec := do(t, a.Require(scope, okHandler), h); rec.Code != http.StatusOK {
				t.Fatalf("scope %s, headers %v: status %d, want 200", scope, h, rec.Code)
			}
		}
	}
}

// TestMiddleware_ErrorMessages: v3 answered plain text such as
// "unauthorized: invalid token"; v4 answers the typed JSON {error,
// message} of the other v4 errors.
func TestMiddleware_ErrorMessages(t *testing.T) {
	a := NewAuthenticator("right-token")
	tests := []struct {
		name    string
		headers map[string]string
		status  int
		code    string
	}{
		{"missing header", nil, 401, CodeUnauthorized},
		{"basic only", map[string]string{"Authorization": "Basic abc"}, 401, CodeUnauthorized},
		{"invalid token", map[string]string{"Authorization": "Bearer wrong"}, 401, CodeUnauthorized},
		{"too long", map[string]string{TokenHeader: strings.Repeat("x", MaxSecretBytes+1)}, 401, CodeUnauthorized},
		{"two different", map[string]string{"Authorization": "Bearer right-token", TokenHeader: "other"}, 401, CodeTokenConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, a.Require(ScopeRead, okHandler), tc.headers)
			if rec.Code != tc.status || errorCode(t, rec) != tc.code {
				t.Fatalf("status %d body %s, want %d %s", rec.Code, rec.Body.String(), tc.status, tc.code)
			}
			if strings.Contains(rec.Body.String(), "right-token") {
				t.Fatal("the error body holds the secret")
			}
		})
	}
	// The same secret in both headers is not a conflict.
	if rec := do(t, a.Require(ScopeRead, okHandler), map[string]string{"Authorization": "Bearer right-token", TokenHeader: "right-token"}); rec.Code != 200 {
		t.Fatalf("same secret twice: status %d", rec.Code)
	}
}

func TestParseCredentials(t *testing.T) {
	good := "# comment\n\n  dashboard\tread,stream,system  " + HashSecret(fullSecret) + "\ncli read,read " + strings.ToUpper(HashSecret(readSecret)) + "\n"
	creds, err := ParseCredentials([]byte(good))
	if err != nil || len(creds) != 2 || creds[0].ID != "dashboard" || len(creds[1].Scopes) != 1 {
		t.Fatalf("got %+v, %v", creds, err)
	}
	bad := map[string]string{
		"two fields":    "a read",
		"bad id":        "a/b read " + HashSecret("x"),
		"reserved id":   "env read " + HashSecret("x"),
		"duplicate id":  "a read " + HashSecret("x") + "\na read " + HashSecret("y"),
		"unknown scope": "a admin " + HashSecret("x"),
		"empty scope":   "a read, " + HashSecret("x"),
		"short hash":    "a read abcd",
		"not hex":       "a read " + strings.Repeat("z", 64),
	}
	for name, in := range bad {
		if _, err := ParseCredentials([]byte(in)); err == nil {
			t.Errorf("%s: accepted %q", name, in)
		}
	}
	// Errors name the line, never the hash.
	_, err = ParseCredentials([]byte("a read " + HashSecret("x") + "\nb nope " + HashSecret("y")))
	if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), HashSecret("y")) {
		t.Fatalf("error %v", err)
	}
}

func TestAgentReadOnlyCredentialDeniedSystem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	writeCreds(t, path, "cli read "+HashSecret(readSecret), "dashboard read,stream,system "+HashSecret(fullSecret))
	a, err := New(Options{TokensFile: path})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		secret, scope string
		want          int
	}{
		{readSecret, ScopeRead, 200},
		{readSecret, ScopeStream, 403},
		{readSecret, ScopeSystem, 403},
		{fullSecret, ScopeSystem, 200},
	}
	for _, c := range cases {
		rec := do(t, a.Require(c.scope, okHandler), map[string]string{TokenHeader: c.secret})
		if rec.Code != c.want {
			t.Errorf("%s on %s: status %d, want %d", c.secret, c.scope, rec.Code, c.want)
		}
		if c.want == 403 && errorCode(t, rec) != CodeForbidden {
			t.Errorf("403 without the forbidden code")
		}
	}
}

func TestAgentCredentialRevocationReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	writeCreds(t, path, "dashboard read,stream "+HashSecret(fullSecret), "cli read "+HashSecret(readSecret))
	a, err := New(Options{TokensFile: path})
	if err != nil {
		t.Fatal(err)
	}
	var reloads atomic.Int32
	a.OnReload(func(int, error) { reloads.Add(1) })

	// An open stream with the dashboard credential.
	started, ended := make(chan struct{}), make(chan error, 1)
	stream := a.Require(ScopeStream, func(w http.ResponseWriter, r *http.Request) {
		if CredentialID(r.Context()) != "dashboard" {
			t.Errorf("credential id %q", CredentialID(r.Context()))
		}
		close(started)
		select {
		case <-r.Context().Done():
			ended <- r.Context().Err()
		case <-time.After(5 * time.Second):
			ended <- errors.New("stream not ended")
		}
	})
	go do(t, stream, map[string]string{"Authorization": "Bearer " + fullSecret})
	<-started

	// The cli line changes only: the stream stays open.
	writeCreds(t, path, "dashboard read,stream "+HashSecret(fullSecret), "cli read "+HashSecret("rotated"))
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		t.Fatalf("stream ended by an unrelated change: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if rec := do(t, a.Require(ScopeRead, okHandler), map[string]string{TokenHeader: readSecret}); rec.Code != 401 {
		t.Fatalf("rotated-out secret: status %d, want 401", rec.Code)
	}

	// A broken file keeps the entries in force.
	writeCreds(t, path, "dashboard read,stream")
	if err := a.Reload(); err == nil {
		t.Fatal("a broken file reloaded without error")
	}
	if a.Count() != 2 {
		t.Fatalf("count after a broken file %d, want 2", a.Count())
	}

	// Removing the dashboard line ends its stream and refuses it next time.
	writeCreds(t, path, "cli read "+HashSecret("rotated"))
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stream ended with %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("open stream not ended after its credential was removed")
	}
	if rec := do(t, a.Require(ScopeRead, okHandler), map[string]string{TokenHeader: fullSecret}); rec.Code != 401 {
		t.Fatalf("removed credential: status %d, want 401", rec.Code)
	}

	// Watch picks up a change without a call to Reload.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Watch(ctx, 10*time.Millisecond)
	writeCreds(t, path, "cli read "+HashSecret("rotated"), "dashboard read,stream,system "+HashSecret(fullSecret))
	deadline := time.Now().Add(3 * time.Second)
	for do(t, a.Require(ScopeSystem, okHandler), map[string]string{TokenHeader: fullSecret}).Code != 200 {
		if time.Now().After(deadline) {
			t.Fatal("Watch did not load the new entry")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := reloads.Load(); n < 3 {
		t.Fatalf("OnReload calls %d, want at least 3", n)
	}
}

func TestAgentCredentialScopeRemovedEndsStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	writeCreds(t, path, "dashboard read,stream "+HashSecret(fullSecret))
	a, err := New(Options{TokensFile: path, Token: "synthetic-env-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Count() != 2 {
		t.Fatalf("count %d, want 2 (env + file)", a.Count())
	}
	started, ended := make(chan struct{}), make(chan struct{})
	go do(t, a.Require(ScopeStream, func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(ended)
	}), map[string]string{TokenHeader: fullSecret})
	<-started
	writeCreds(t, path, "dashboard read "+HashSecret(fullSecret))
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("stream kept after its scope was removed")
	}
	// Deleting the file removes its entries; the env entry stays.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil || a.Count() != 1 {
		t.Fatalf("after removing the file: count %d, %v", a.Count(), err)
	}
}

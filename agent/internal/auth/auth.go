// Package auth decides who may call the agent.
//
// The agent accepts only its own credentials: a set of entries, each with an
// ID, a list of scopes and the SHA-256 of a secret, read from a file
// (TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE) and kept up to date while the agent
// runs. TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN adds one entry with every scope.
// Without any credential the agent does not start, unless authentication is
// turned off on purpose with TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true.
//
// A caller sends its secret in "Authorization: Bearer <secret>" or in the
// X-Agent-Token header. The second one lets a reverse proxy in front of the
// agent use Authorization for its own Basic Auth. Proxy credentials (Basic
// Auth, Pangolin's P-Access-Token headers, cookies) never count as an agent
// credential.
package auth

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Scopes an agent credential can hold.
const (
	// ScopeRead covers the log reads: access and error logs and single
	// lines.
	ScopeRead = "read"
	// ScopeStream covers the log streams.
	ScopeStream = "stream"
	// ScopeSystem covers the host's system logs and resources and the
	// notification relay.
	ScopeSystem = "system"
)

// AllScopes is every scope, in a fixed order.
var AllScopes = []string{ScopeRead, ScopeStream, ScopeSystem}

// TokenHeader is the header that carries the agent credential when a proxy
// in front of the agent owns Authorization.
const TokenHeader = "X-Agent-Token"

// EnvCredentialID is the ID of the entry TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN
// adds. A file entry may not use it.
const EnvCredentialID = "env"

// Error codes of the JSON error bodies.
const (
	CodeUnauthorized  = "unauthorized"
	CodeForbidden     = "forbidden"
	CodeTokenConflict = "token_conflict"
)

// MaxSecretBytes bounds a presented secret; longer ones are refused before
// any hashing.
const MaxSecretBytes = 1024

// Credential is one entry of the credential set.
type Credential struct {
	ID     string
	Scopes []string
	hash   [sha256.Size]byte
}

// Allows reports whether the credential holds scope.
func (c Credential) Allows(scope string) bool { return slices.Contains(c.Scopes, scope) }

// HashSecret returns the hex SHA-256 of a secret, as the credential file
// holds it.
func HashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// ParseCredentials reads a credential file: one entry per line, three
// fields separated by spaces or tabs: an ID, a comma-separated scope list
// and the hex SHA-256 of the secret. Blank lines and lines starting with #
// are skipped.
//
//	# id        scopes              sha256 of the secret
//	dashboard   read,stream,system  <64 hex digits>
//	cli         read                <64 hex digits>
func ParseCredentials(data []byte) ([]Credential, error) {
	var out []Credential
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			return nil, fmt.Errorf("line %d: want 3 fields (id, scopes, sha256), got %d", n, len(f))
		}
		id, scopeList, sum := f[0], f[1], f[2]
		if !validID(id) {
			return nil, fmt.Errorf("line %d: the id must be 1 to 64 letters, digits, '.', '_' or '-'", n)
		}
		if id == EnvCredentialID {
			return nil, fmt.Errorf("line %d: the id %q is kept for TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN", n, id)
		}
		if seen[id] {
			return nil, fmt.Errorf("line %d: the id %q is listed twice", n, id)
		}
		seen[id] = true
		var scopes []string
		for s := range strings.SplitSeq(scopeList, ",") {
			if !slices.Contains(AllScopes, s) {
				return nil, fmt.Errorf("line %d: unknown scope %q (want read, stream or system)", n, s)
			}
			if !slices.Contains(scopes, s) {
				scopes = append(scopes, s)
			}
		}
		raw, err := hex.DecodeString(strings.ToLower(sum))
		if err != nil || len(raw) != sha256.Size {
			return nil, fmt.Errorf("line %d: the third field must be 64 hex digits (the sha256 of the secret)", n)
		}
		c := Credential{ID: id, Scopes: scopes}
		copy(c.hash[:], raw)
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("line %d: %w", n+1, err)
	}
	return out, nil
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// Options configure New.
type Options struct {
	// Token is TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN: one entry with every scope.
	Token string
	// TokensFile is TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE.
	TokensFile string
	// Disabled is TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true: every request
	// passes. It can't be combined with a credential.
	Disabled bool
}

// ErrNoCredential means the agent has no credential and authentication is
// not turned off.
var ErrNoCredential = errors.New("no agent credential: set TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN or TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE, or TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true to run without authentication")

// fileState is what was last read from the credential file.
type fileState struct {
	modTime time.Time
	size    int64
	sum     [sha256.Size]byte
	missing bool
}

// Authenticator checks agent credentials. It is safe for concurrent use.
type Authenticator struct {
	disabled bool
	file     string
	static   *Credential

	creds atomic.Pointer[[]Credential]

	mu       sync.Mutex
	last     fileState
	live     map[*liveRequest]struct{}
	onReload func(count int, err error)
}

// liveRequest is a request in progress, so a reload can end it when its
// credential goes away or loses the scope.
type liveRequest struct {
	id     string
	hash   [sha256.Size]byte
	scope  string
	cancel context.CancelFunc
}

// New builds the authenticator and reads the credential file once. It
// returns ErrNoCredential when nothing is configured, and an error when the
// file can't be read or parsed.
func New(o Options) (*Authenticator, error) {
	a := &Authenticator{disabled: o.Disabled, file: o.TokensFile, live: map[*liveRequest]struct{}{}}
	if o.Disabled {
		if o.Token != "" || o.TokensFile != "" {
			return nil, errors.New("TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true can't be combined with TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN or TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE")
		}
		empty := []Credential{}
		a.creds.Store(&empty)
		return a, nil
	}
	if o.Token == "" && o.TokensFile == "" {
		return nil, ErrNoCredential
	}
	if o.Token != "" {
		c := Credential{ID: EnvCredentialID, Scopes: slices.Clone(AllScopes), hash: sha256.Sum256([]byte(o.Token))}
		a.static = &c
	}
	var fileCreds []Credential
	if o.TokensFile != "" {
		creds, st, err := readFile(o.TokensFile)
		if err != nil {
			return nil, err
		}
		if st.missing {
			return nil, fmt.Errorf("credential file %s does not exist", o.TokensFile)
		}
		fileCreds, a.last = creds, st
	}
	all := a.merge(fileCreds)
	if len(all) == 0 {
		return nil, fmt.Errorf("%w (the credential file %s lists no entry)", ErrNoCredential, o.TokensFile)
	}
	a.creds.Store(&all)
	return a, nil
}

// NewAuthenticator returns an authenticator holding one credential with
// every scope. Unlike v3, an empty token does not turn authentication off:
// every request is then refused. Only New with Disabled turns it off.
func NewAuthenticator(token string) *Authenticator {
	a := &Authenticator{live: map[*liveRequest]struct{}{}}
	all := []Credential{}
	if token != "" {
		c := Credential{ID: EnvCredentialID, Scopes: slices.Clone(AllScopes), hash: sha256.Sum256([]byte(token))}
		a.static = &c
		all = append(all, c)
	}
	a.creds.Store(&all)
	return a
}

func (a *Authenticator) merge(fileCreds []Credential) []Credential {
	all := make([]Credential, 0, len(fileCreds)+1)
	if a.static != nil {
		all = append(all, *a.static)
	}
	return append(all, fileCreds...)
}

func readFile(path string) ([]Credential, fileState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fileState{missing: true}, nil
	}
	if err != nil {
		return nil, fileState{}, fmt.Errorf("credential file %s: %w", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fileState{}, fmt.Errorf("credential file %s: %w", path, err)
	}
	creds, err := ParseCredentials(data)
	if err != nil {
		return nil, fileState{}, fmt.Errorf("credential file %s: %w", path, err)
	}
	return creds, fileState{modTime: fi.ModTime(), size: fi.Size(), sum: sha256.Sum256(data)}, nil
}

// Disabled reports whether authentication is off.
func (a *Authenticator) Disabled() bool { return a.disabled }

// Count is the number of credentials in force.
func (a *Authenticator) Count() int { return len(*a.creds.Load()) }

// OnReload sets a function told the outcome of each reload that changed
// something or failed: the number of credentials now in force and the
// error, if the file could not be used. Only counts reach it, never an
// entry.
func (a *Authenticator) OnReload(f func(count int, err error)) {
	a.mu.Lock()
	a.onReload = f
	a.mu.Unlock()
}

// Reload reads the credential file again. A removed file removes every
// entry it held. A file that can't be parsed leaves the entries as they
// were and returns the error. Requests whose credential is gone, changed
// or no longer holds the scope they used are ended.
func (a *Authenticator) Reload() error {
	if a.disabled || a.file == "" {
		return nil
	}
	creds, st, err := readFile(a.file)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		if a.onReload != nil {
			a.onReload(a.Count(), err)
		}
		return err
	}
	if st.missing == a.last.missing && st.sum == a.last.sum {
		a.last = st
		return nil
	}
	a.last = st
	all := a.merge(creds)
	a.creds.Store(&all)
	for lr := range a.live {
		if !stillAllowed(all, lr) {
			lr.cancel()
			delete(a.live, lr)
		}
	}
	if a.onReload != nil {
		a.onReload(len(all), nil)
	}
	return nil
}

// changed reports whether the file's presence, size or time differ from
// the last read, without reading it.
func (a *Authenticator) changed() bool {
	fi, err := os.Stat(a.file)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		return !a.last.missing
	}
	return a.last.missing || !fi.ModTime().Equal(a.last.modTime) || fi.Size() != a.last.size
}

// Watch re-reads the credential file whenever its presence, size or
// modification time changes, checking every interval, until ctx ends.
// The agent's main also calls Reload on SIGHUP.
func (a *Authenticator) Watch(ctx context.Context, interval time.Duration) {
	if a.disabled || a.file == "" {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if a.changed() {
				_ = a.Reload()
			}
		}
	}
}

func stillAllowed(all []Credential, lr *liveRequest) bool {
	for _, c := range all {
		if c.ID == lr.id && c.hash == lr.hash {
			return lr.scope == "" || c.Allows(lr.scope)
		}
	}
	return false
}

// errorBody is the typed JSON error of every refusal.
type errorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	if status == http.StatusUnauthorized {
		h.Set("WWW-Authenticate", `Bearer realm="traefik-log-dashboard-agent"`)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: code, Message: msg})
}

// presented returns the secret a request carries. A Basic Auth header
// belongs to a proxy and is ignored. Two different secrets, one in each
// header, are a conflict.
func presented(r *http.Request) (secret string, conflict bool) {
	var bearer string
	if scheme, v, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		bearer = strings.TrimSpace(v)
	}
	alt := strings.TrimSpace(r.Header.Get(TokenHeader))
	switch {
	case bearer != "" && alt != "" && subtle.ConstantTimeCompare([]byte(bearer), []byte(alt)) != 1:
		return "", true
	case alt != "":
		return alt, false
	default:
		return bearer, false
	}
}

// lookup finds the credential of a secret, comparing every entry's hash in
// constant time.
func (a *Authenticator) lookup(secret string) (Credential, bool) {
	sum := sha256.Sum256([]byte(secret))
	var found Credential
	ok := false
	for _, c := range *a.creds.Load() {
		if subtle.ConstantTimeCompare(sum[:], c.hash[:]) == 1 && !ok {
			found, ok = c, true
		}
	}
	return found, ok
}

// Require lets a request through only with a credential that holds scope.
// The request's context ends when a reload removes or changes its
// credential or takes the scope away, which ends an open stream.
func (a *Authenticator) Require(scope string, next http.HandlerFunc) http.HandlerFunc {
	return a.require(scope, next)
}

// RequireAny lets a request through with any valid credential, whatever its
// scopes. The handler reads them with HasScope.
func (a *Authenticator) RequireAny(next http.HandlerFunc) http.HandlerFunc {
	return a.require("", next)
}

// Optional never refuses a request: one with a valid credential reaches
// next with its scopes, as RequireAny gives them; one without, or with a
// credential that is not valid, reaches it with none. Use it only for a
// route that must answer anonymous callers, such as v3's status, and that
// shows more to a credential.
func (a *Authenticator) Optional(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.disabled {
			next(w, r.WithContext(context.WithValue(r.Context(), scopesKey{}, AllScopes)))
			return
		}
		secret, conflict := presented(r)
		if conflict || secret == "" || len(secret) > MaxSecretBytes {
			next(w, r)
			return
		}
		c, ok := a.lookup(secret)
		if !ok {
			next(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), credKey{}, c.ID)
		next(w, r.WithContext(context.WithValue(ctx, scopesKey{}, slices.Clone(c.Scopes))))
	}
}

// require is Require; scope "" accepts any scope.
func (a *Authenticator) require(scope string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.disabled {
			next(w, r.WithContext(context.WithValue(r.Context(), scopesKey{}, AllScopes)))
			return
		}
		secret, conflict := presented(r)
		switch {
		case conflict:
			writeError(w, http.StatusUnauthorized, CodeTokenConflict, "The request carries two different agent credentials.")
			return
		case secret == "":
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "An agent credential is required.")
			return
		case len(secret) > MaxSecretBytes:
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "The agent credential is not valid.")
			return
		}
		c, ok := a.lookup(secret)
		if !ok {
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "The agent credential is not valid.")
			return
		}
		if scope != "" && !c.Allows(scope) {
			writeError(w, http.StatusForbidden, CodeForbidden, "The agent credential does not allow this operation.")
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		lr := &liveRequest{id: c.ID, hash: c.hash, scope: scope, cancel: cancel}
		a.mu.Lock()
		// A reload may have run between the lookup and here.
		if !stillAllowed(*a.creds.Load(), lr) {
			a.mu.Unlock()
			cancel()
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "The agent credential is not valid.")
			return
		}
		a.live[lr] = struct{}{}
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			delete(a.live, lr)
			a.mu.Unlock()
			cancel()
		}()
		ctx = context.WithValue(ctx, credKey{}, c.ID)
		next(w, r.WithContext(context.WithValue(ctx, scopesKey{}, slices.Clone(c.Scopes))))
	}
}

type credKey struct{}

type scopesKey struct{}

// HasScope reports whether the request's credential holds scope. With
// authentication off every scope is held; on a route with no credential
// none is.
func HasScope(ctx context.Context, scope string) bool {
	scopes, _ := ctx.Value(scopesKey{}).([]string)
	return slices.Contains(scopes, scope)
}

// CredentialID returns the ID of the credential a request came with, ""
// when authentication is off or the route needs none. It is never a secret.
func CredentialID(ctx context.Context) string {
	id, _ := ctx.Value(credKey{}).(string)
	return id
}

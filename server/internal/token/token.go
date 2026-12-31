// Package token issues, checks and revokes API tokens: the credential of
// scripts, the CLI and other clients that keep no browser session.
//
// A token reads tld_<id>_<secret>. The ID is public and names the token in
// the API; the store keeps only the SHA-256 of the 256-bit secret, and the
// full token is shown once, when it is created. A token carries scopes
// (permission names from the contract) and may be limited to some agents.
// The policy (package policy) lets each request use only the scopes its
// owner still holds, on agents its owner may still see, so a token never
// outlives its owner's permissions; a disabled or deleted owner's tokens
// stop working.
//
// Clients send a token as "Authorization: Bearer <token>" or in the
// X-TLD-Token header. A Basic Auth proxy in front of the dashboard owns
// the Authorization header; its Basic credentials are never an identity
// here, and only X-TLD-Token then counts. Two different tokens in the two
// headers are refused.
package token

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Token text and headers.
const (
	// Prefix starts every token, so secret scanners and people can tell
	// one apart.
	Prefix = "tld"
	// Header is the token header that a Basic Auth proxy leaves alone.
	Header = "X-TLD-Token"
)

// Expiry.
const (
	DefaultLifetime = 90 * 24 * time.Hour
	MaxLifetime     = 365 * 24 * time.Hour
	MinLifetime     = 24 * time.Hour
)

const (
	idBytes     = 8
	idLen       = 2 * idBytes
	secretBytes = 32
	secretLen   = 43
	tokenLen    = len(Prefix) + 1 + idLen + 1 + secretLen
	// touchEvery bounds last-used writes to one a minute per token.
	touchEvery = time.Minute
)

// agentID is the contract's Id pattern.
var agentID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ErrNoToken means the request carries no API token.
var ErrNoToken = fmt.Errorf("%w: no API token", auth.ErrUnauthenticated)

// errRejected is every refusal of a token that was sent: malformed,
// unknown, wrong secret, revoked, expired or a disabled owner. One error
// for all, so a client learns nothing about which.
var errRejected = fmt.Errorf("%w: API token refused", auth.ErrUnauthenticated)

// InputError is a token request the service refuses.
type InputError struct {
	Field   string
	Message string
}

func (e *InputError) Error() string { return "token: " + e.Field + ": " + e.Message }

// Options are what New needs.
type Options struct {
	Store store.APITokens
	// Policy tells what the owner holds, role and grants, when a token is
	// made: its scopes must be among them. Nil means policy.RoleOnly.
	Policy policy.Source
	// AgentKnown reports whether an agent exists; nil accepts any ID.
	AgentKnown func(ctx context.Context, id string) (bool, error)
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Service manages API tokens. It is safe for concurrent use.
type Service struct {
	o Options
}

// New returns the token service.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Policy == nil {
		o.Policy = policy.RoleOnly{}
	}
	return &Service{o: o}
}

// Hash is the form a secret is stored in: the hex SHA-256.
func Hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// Request is a new token as its owner asks for it.
type Request struct {
	Name   string
	Scopes []string
	// AgentIDs limits the token to these agents; nil means no limit.
	AgentIDs []string
	// Lifetime is how long the token lasts; zero means DefaultLifetime.
	Lifetime time.Duration
}

// Create issues a token for owner and returns its full text, which is
// never available again, and its record.
func (s *Service) Create(ctx context.Context, owner store.User, in Request) (string, store.APIToken, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > store.MaxTokenNameLen || !utf8.ValidString(name) {
		return "", store.APIToken{}, &InputError{"name", fmt.Sprintf("must be 1 to %d characters", store.MaxTokenNameLen)}
	}
	sub, err := s.o.Policy.Subject(ctx, auth.Principal{ID: owner.ID, Username: owner.Username, Role: owner.Role})
	if err != nil {
		return "", store.APIToken{}, err
	}
	scopes, err := checkScopes(sub.Permissions(), in.Scopes)
	if err != nil {
		return "", store.APIToken{}, err
	}
	agents, err := s.checkAgents(ctx, in.AgentIDs)
	if err != nil {
		return "", store.APIToken{}, err
	}
	life := in.Lifetime
	switch {
	case life == 0:
		life = DefaultLifetime
	case life < MinLifetime || life > MaxLifetime:
		return "", store.APIToken{}, &InputError{"expiresInDays", "must be 1 to 365 days"}
	}
	var id [idBytes]byte
	var secret [secretBytes]byte
	_, _ = rand.Read(id[:]) // crypto/rand.Read never fails
	_, _ = rand.Read(secret[:])
	idText := hex.EncodeToString(id[:])
	secretText := base64.RawURLEncoding.EncodeToString(secret[:])
	now := s.o.Now().UTC()
	ctx = audit.Attach(ctx, audit.Entry{Action: audit.TokenCreated, TargetID: idText, Details: audit.Details{
		Scopes: scopes, AgentIDs: agents, ExpiresInDays: int(life / (24 * time.Hour))}})
	t, err := s.o.Store.Create(ctx, store.NewAPIToken{
		ID: idText, UserID: owner.ID, Name: name, SecretHash: Hash(secretText),
		Scopes: scopes, AgentIDs: agents, CreatedAt: now, ExpiresAt: now.Add(life),
	})
	if err != nil {
		return "", store.APIToken{}, err
	}
	return Prefix + "_" + idText + "_" + secretText, t, nil
}

// checkScopes keeps each scope once, sorted, and refuses one the owner
// does not hold: a token never starts with more than its owner has.
func checkScopes(held, scopes []string) ([]string, error) {
	if len(scopes) == 0 || len(scopes) > store.MaxTokenScopes {
		return nil, &InputError{"scopes", fmt.Sprintf("must name 1 to %d permissions", store.MaxTokenScopes)}
	}
	out := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		if !slices.Contains(held, sc) {
			return nil, &InputError{"scopes", fmt.Sprintf("%q is not a permission you hold", sc)}
		}
		if !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Service) checkAgents(ctx context.Context, ids []string) ([]string, error) {
	if ids == nil {
		return nil, nil
	}
	if len(ids) > store.MaxTokenAgentIDs {
		return nil, &InputError{"agentIds", fmt.Sprintf("may name at most %d agents", store.MaxTokenAgentIDs)}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if slices.Contains(out, id) {
			continue
		}
		if !agentID.MatchString(id) {
			return nil, &InputError{"agentIds", "holds a value that is not an agent ID"}
		}
		if s.o.AgentKnown != nil {
			known, err := s.o.AgentKnown(ctx, id)
			if err != nil {
				return nil, err
			}
			if !known {
				return nil, &InputError{"agentIds", fmt.Sprintf("no agent has the ID %q", id)}
			}
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

// List returns the user's live tokens, newest first.
func (s *Service) List(ctx context.Context, userID string) ([]store.APIToken, error) {
	return s.o.Store.List(ctx, userID, s.o.Now().UTC())
}

// Revoke ends one of the user's tokens. Streams open with it end at their
// next check; the API tells them at once (policy.Changes).
func (s *Service) Revoke(ctx context.Context, userID, id string) error {
	ctx = audit.Attach(ctx, audit.Entry{Action: audit.TokenRevoked, TargetID: id})
	return s.o.Store.Revoke(ctx, userID, id, s.o.Now().UTC())
}

// looksLike reports whether v is shaped like a token, without checking it.
func looksLike(v string) bool {
	return strings.HasPrefix(v, Prefix+"_")
}

// fromRequest returns the token a request carries. A Bearer value counts
// only when it is shaped like a token, so a proxy that puts its own bearer
// credential there does not stop the session cookie from working.
func fromRequest(r *http.Request) (string, error) {
	alt := strings.TrimSpace(r.Header.Get(Header))
	bearer, ok := auth.BearerToken(r)
	if !ok || !looksLike(bearer) {
		bearer = ""
	}
	switch {
	case alt != "" && bearer != "" && subtle.ConstantTimeCompare([]byte(alt), []byte(bearer)) != 1:
		return "", auth.ErrCredentialConflict
	case alt != "":
		return alt, nil
	case bearer != "":
		return bearer, nil
	}
	return "", ErrNoToken
}

// Present reports whether the request carries an API token (or two), so
// the token, not the session cookie, decides who sent it.
func Present(r *http.Request) bool {
	_, err := fromRequest(r)
	return !errors.Is(err, ErrNoToken)
}

// parse splits a token into its ID and secret.
func parse(v string) (id, secret string, ok bool) {
	if len(v) != tokenLen || !looksLike(v) {
		return "", "", false
	}
	id, secret = v[len(Prefix)+1:len(Prefix)+1+idLen], v[len(Prefix)+1+idLen+1:]
	if v[len(Prefix)+1+idLen] != '_' {
		return "", "", false
	}
	if _, err := hex.DecodeString(id); err != nil || strings.ToLower(id) != id {
		return "", "", false
	}
	if _, err := base64.RawURLEncoding.DecodeString(secret); err != nil {
		return "", "", false
	}
	return id, secret, true
}

// Authenticate implements auth.Authenticator with an API token. It returns
// ErrNoToken when the request carries none.
func (s *Service) Authenticate(r *http.Request) (auth.Principal, error) {
	v, err := fromRequest(r)
	if err != nil {
		return auth.Principal{}, err
	}
	id, secret, ok := parse(v)
	if !ok {
		return auth.Principal{}, errRejected
	}
	ctx := r.Context()
	t, hash, owner, err := s.o.Store.Lookup(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return auth.Principal{}, errRejected
	case err != nil:
		return auth.Principal{}, err
	}
	if subtle.ConstantTimeCompare([]byte(Hash(secret)), []byte(hash)) != 1 {
		return auth.Principal{}, errRejected
	}
	now := s.o.Now().UTC()
	if !t.Live(now) || owner.Disabled {
		return auth.Principal{}, errRejected
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) >= touchEvery {
		err := s.o.Store.Touch(ctx, t.ID, now)
		switch {
		case errors.Is(err, store.ErrNotFound): // revoked meanwhile
			return auth.Principal{}, errRejected
		case err != nil:
			return auth.Principal{}, err
		}
	}
	// The policy intersects the scopes with what the owner holds at each
	// request, and the agents with the ones the owner may see.
	scopes := t.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return auth.Principal{
		ID: owner.ID, Username: owner.Username, Role: owner.Role, TokenID: t.ID,
		Scopes: slices.Clone(scopes), AgentIDs: slices.Clone(t.AgentIDs),
	}, nil
}

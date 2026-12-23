package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"
)

// APIToken is a user's API token. Only the SHA-256 of its secret is
// stored; the full token is shown once, when it is created.
type APIToken struct {
	ID     string
	UserID string
	Name   string
	// Scopes are the permissions the token may use, never more than its
	// owner holds at the time of each request.
	Scopes []string
	// AgentIDs limits the token to these agents; nil means every agent
	// its owner may use.
	AgentIDs   []string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// Live reports whether the token is neither revoked nor expired at now.
func (t APIToken) Live(now time.Time) bool {
	return t.RevokedAt == nil && now.Before(t.ExpiresAt)
}

// NewAPIToken is the input to APITokens.Create. SecretHash is the hex
// SHA-256 of the secret.
type NewAPIToken struct {
	ID         string
	UserID     string
	Name       string
	SecretHash string
	Scopes     []string
	AgentIDs   []string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// APITokens stores API tokens.
type APITokens interface {
	// Create returns ErrConflict when the ID is taken.
	Create(ctx context.Context, in NewAPIToken) (APIToken, error)
	// Lookup finds a token by ID with its secret hash and owner, revoked
	// or not. The caller compares the hash and checks Live and the owner.
	Lookup(ctx context.Context, id string) (APIToken, string, User, error)
	// List returns the user's live tokens at now, newest first.
	List(ctx context.Context, userID string, now time.Time) ([]APIToken, error)
	// Touch records use of a token.
	Touch(ctx context.Context, id string, at time.Time) error
	// Revoke ends one unrevoked token of the user; ErrNotFound when it is
	// not one.
	Revoke(ctx context.Context, userID, id string, at time.Time) error
	// RevokeUser ends every unrevoked token of the user and returns how
	// many it ended.
	RevokeUser(ctx context.Context, userID string, at time.Time) (int64, error)
}

// Limits on a stored token.
const (
	MaxTokenNameLen  = 128
	MaxTokenScopes   = 64
	MaxTokenAgentIDs = 100
)

// ValidateNewAPIToken checks a token before it is stored.
func ValidateNewAPIToken(in NewAPIToken) error {
	switch {
	case in.ID == "" || len(in.ID) > 64:
		return invalid("token ID must be 1 to 64 characters")
	case len(in.SecretHash) != 64:
		return invalid("token secret hash must be 64 hex digits")
	case in.UserID == "":
		return invalid("token has no owner")
	case in.Name == "" || utf8.RuneCountInString(in.Name) > MaxTokenNameLen || !utf8.ValidString(in.Name):
		return invalid("token name must be 1 to %d characters", MaxTokenNameLen)
	case len(in.Scopes) == 0 || len(in.Scopes) > MaxTokenScopes:
		return invalid("token must have 1 to %d scopes", MaxTokenScopes)
	case in.AgentIDs != nil && len(in.AgentIDs) > MaxTokenAgentIDs:
		return invalid("token may name at most %d agents", MaxTokenAgentIDs)
	case !in.CreatedAt.Before(in.ExpiresAt):
		return invalid("token expiry must follow its creation")
	}
	return nil
}

// NewAPITokenRecord is the token APITokens.Create stores for in, with times
// in UTC to the microsecond.
func NewAPITokenRecord(in NewAPIToken) APIToken {
	return APIToken{
		ID: in.ID, UserID: in.UserID, Name: in.Name,
		Scopes: append([]string(nil), in.Scopes...), AgentIDs: cloneOrNil(in.AgentIDs),
		CreatedAt: in.CreatedAt.UTC().Truncate(time.Microsecond),
		ExpiresAt: in.ExpiresAt.UTC().Truncate(time.Microsecond),
	}
}

func cloneOrNil(s []string) []string {
	if s == nil {
		return nil
	}
	return append([]string{}, s...)
}

// EncodeTokenLists is how engines keep scopes and agent IDs: JSON text,
// with agent IDs NULL when the token is not limited to agents.
func EncodeTokenLists(t APIToken) (scopes string, agents *string) {
	b, _ := json.Marshal(t.Scopes) // a []string always encodes
	scopes = string(b)
	if t.AgentIDs != nil {
		b, _ := json.Marshal(t.AgentIDs)
		s := string(b)
		agents = &s
	}
	return scopes, agents
}

// DecodeTokenLists reverses EncodeTokenLists.
func DecodeTokenLists(t *APIToken, scopes string, agents *string) error {
	if err := json.Unmarshal([]byte(scopes), &t.Scopes); err != nil {
		return fmt.Errorf("%w: api_tokens: scopes: %v", ErrUnavailable, err)
	}
	t.AgentIDs = nil
	if agents != nil {
		t.AgentIDs = []string{}
		if err := json.Unmarshal([]byte(*agents), &t.AgentIDs); err != nil {
			return fmt.Errorf("%w: api_tokens: agent_ids: %v", ErrUnavailable, err)
		}
	}
	return nil
}

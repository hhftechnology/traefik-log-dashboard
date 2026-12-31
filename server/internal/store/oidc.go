package store

import (
	"context"
	"time"
)

// OIDCIdentity binds an account at an OpenID Connect provider to a user.
// The pair (Issuer, Subject) is unique; an email address never binds.
type OIDCIdentity struct {
	UserID       string
	Issuer       string
	Subject      string
	CreatedAt    time.Time
	LastSignInAt *time.Time
}

// OIDC client kinds of a pending sign-in.
const (
	OIDCClientWeb    = "web"
	OIDCClientMobile = "mobile"
)

// OIDCPending is a sign-in that was sent to the provider and has not come
// back yet. It is kept only by the SHA-256 of its state and taken once.
type OIDCPending struct {
	// StateHash is the hex SHA-256 of the state sent to the provider.
	StateHash string
	// BindingHash is the hex SHA-256 of the value in the browser cookie
	// that started the sign-in; the callback must carry the same value.
	BindingHash  string
	Nonce        string
	PKCEVerifier string
	// ReturnTo is the path a web sign-in returns to.
	ReturnTo   string
	ClientKind string // OIDCClientWeb or OIDCClientMobile
	// AppChallenge, AppRedirect and AppState are set for a mobile sign-in.
	AppChallenge string
	AppRedirect  string
	AppState     string
	// LinkUserID is set when a signed-in user links a provider account
	// instead of signing in.
	LinkUserID string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// OIDCAppCode is the single-use code a mobile sign-in hands the app,
// kept by its SHA-256 and bound to the app's PKCE challenge.
type OIDCAppCode struct {
	CodeHash     string
	UserID       string
	AppChallenge string
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// OIDC stores provider identities and the short-lived state of
// OpenID Connect sign-ins.
type OIDC interface {
	// CreatePending stores a pending sign-in; ErrConflict when its state
	// hash exists.
	CreatePending(ctx context.Context, p OIDCPending) error
	// TakePending deletes the pending sign-in and returns it. It returns
	// ErrNotFound when none exists or it expired before now, so a state
	// works once.
	TakePending(ctx context.Context, stateHash string, now time.Time) (OIDCPending, error)
	// Identity finds the binding of (issuer, subject) with its user.
	Identity(ctx context.Context, issuer, subject string) (OIDCIdentity, User, error)
	// Identities lists the user's bindings.
	Identities(ctx context.Context, userID string) ([]OIDCIdentity, error)
	// CreateUserWithIdentity creates a user and its binding in one
	// transaction. ErrConflict when the username or the binding exists.
	CreateUserWithIdentity(ctx context.Context, in NewUser, issuer, subject string) (User, error)
	// Link binds (issuer, subject) to an existing user; ErrConflict when
	// it is bound already, ErrNotFound when the user does not exist.
	Link(ctx context.Context, userID, issuer, subject string) (OIDCIdentity, error)
	// RecordSignIn sets the binding's and the user's last sign-in time.
	RecordSignIn(ctx context.Context, issuer, subject string, at time.Time) error
	// CreateAppCode stores a mobile app code.
	CreateAppCode(ctx context.Context, c OIDCAppCode) error
	// TakeAppCode deletes the code and returns it; ErrNotFound when none
	// exists or it expired before now.
	TakeAppCode(ctx context.Context, codeHash string, now time.Time) (OIDCAppCode, error)
	// Prune deletes pending sign-ins and app codes that expired before
	// now.
	Prune(ctx context.Context, now time.Time) (int64, error)
}

// ValidateOIDCPending checks a pending sign-in before it is stored.
func ValidateOIDCPending(p OIDCPending) error {
	switch {
	case len(p.StateHash) != 64 || len(p.BindingHash) != 64:
		return invalid("state and binding hashes must be 64 hex digits")
	case p.Nonce == "" || p.PKCEVerifier == "":
		return invalid("pending sign-in has no nonce or PKCE verifier")
	case p.ClientKind != OIDCClientWeb && p.ClientKind != OIDCClientMobile:
		return invalid("client kind %q is unknown", p.ClientKind)
	case p.ClientKind == OIDCClientMobile && (p.AppChallenge == "" || p.AppRedirect == ""):
		return invalid("mobile sign-in has no app challenge or redirect")
	case !p.CreatedAt.Before(p.ExpiresAt):
		return invalid("pending sign-in must expire after its creation")
	}
	return nil
}

// ValidateOIDCIdentity checks the issuer and subject of a binding.
func ValidateOIDCIdentity(issuer, subject string) error {
	if issuer == "" || len(issuer) > 512 || subject == "" || len(subject) > 255 {
		return invalid("issuer must be 1 to 512 bytes and subject 1 to 255")
	}
	return nil
}

// ValidateOIDCAppCode checks an app code before it is stored.
func ValidateOIDCAppCode(c OIDCAppCode) error {
	switch {
	case len(c.CodeHash) != 64:
		return invalid("app code hash must be 64 hex digits")
	case c.UserID == "" || c.AppChallenge == "":
		return invalid("app code has no user or challenge")
	case !c.CreatedAt.Before(c.ExpiresAt):
		return invalid("app code must expire after its creation")
	}
	return nil
}

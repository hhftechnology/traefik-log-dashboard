package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/token"
)

// AccountsOptions are what NewAccounts needs.
type AccountsOptions struct {
	Users store.Users
	// Hasher hashes new passwords; nil means NewArgon2id.
	Hasher PasswordHasher
	Logger *slog.Logger
}

// Accounts is what administrators do to users: create, change, disable,
// delete and reset passwords. The last enabled administrator can't be
// demoted, disabled or deleted (store.ErrConflict).
type Accounts struct {
	o AccountsOptions
}

// NewAccounts returns the account operations over o.Users.
func NewAccounts(o AccountsOptions) *Accounts {
	if o.Hasher == nil {
		o.Hasher = NewArgon2id()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Accounts{o: o}
}

// NewAccount is a user an administrator creates. An empty Role means
// viewer, the least privilege.
type NewAccount struct {
	Username    string
	DisplayName *string
	Role        string
	Password    string
}

// Create adds a user. It returns an error wrapping ErrInvalidInput for a
// password outside the policy, store.ErrInvalid for other bad fields and
// store.ErrConflict for a taken username.
func (a *Accounts) Create(ctx context.Context, in NewAccount) (store.User, error) {
	if in.Role == "" {
		in.Role = store.RoleViewer
	}
	if err := CheckPassword(in.Password, false); err != nil {
		return store.User{}, err
	}
	hash, err := a.o.Hasher.Hash(in.Password)
	if err != nil {
		return store.User{}, fmt.Errorf("identity: hash password: %w", err)
	}
	ctx = audit.Attach(ctx, audit.Entry{Action: audit.UserCreated, Details: audit.Details{Role: in.Role, Method: "password"}})
	u, err := a.o.Users.Create(ctx, store.NewUser{Username: in.Username, DisplayName: in.DisplayName, Role: in.Role, PasswordHash: hash})
	if err != nil {
		return store.User{}, err
	}
	a.o.Logger.InfoContext(ctx, "user created", "user_id", u.ID, "role", u.Role)
	return u, nil
}

// AccountPatch is an administrator's change to a user. A new password, a
// new role or disabling the user ends every session of that user.
type AccountPatch struct {
	SetDisplayName bool
	DisplayName    *string
	Role           *string
	Disabled       *bool
	Password       *string
}

// Update changes a user. The audit log records a new role, disabling or
// enabling, and a password reset, in the same transaction as the change.
func (a *Accounts) Update(ctx context.Context, id string, p AccountPatch) (store.User, error) {
	sp := store.UserPatch{SetDisplayName: p.SetDisplayName, DisplayName: p.DisplayName, Role: p.Role, Disabled: p.Disabled}
	cur, err := a.o.Users.Get(ctx, id)
	if err != nil {
		return store.User{}, err
	}
	if p.Password != nil {
		// The shorter minimum holds only for a user with an authenticator.
		if err := CheckPassword(*p.Password, cur.SecondFactor); err != nil {
			return store.User{}, err
		}
		hash, err := a.o.Hasher.Hash(*p.Password)
		if err != nil {
			return store.User{}, fmt.Errorf("identity: hash password: %w", err)
		}
		sp.PasswordHash = &hash
	}
	u, err := a.o.Users.Update(audit.Attach(ctx, accountEntries(cur, p)...), id, sp)
	if err != nil {
		return store.User{}, err
	}
	a.o.Logger.InfoContext(ctx, "user changed", "user_id", u.ID, "role", u.Role, "disabled", u.Disabled,
		"password_reset", p.Password != nil)
	return u, nil
}

// accountEntries are the audit entries of an administrator's change to
// cur. A change of display name alone records nothing.
func accountEntries(cur store.User, p AccountPatch) []audit.Entry {
	var out []audit.Entry
	if p.Role != nil && *p.Role != cur.Role {
		out = append(out, audit.Entry{Action: audit.UserRoleChanged, TargetID: cur.ID,
			Details: audit.Details{Role: *p.Role, OldRole: cur.Role}})
	}
	if p.Disabled != nil && *p.Disabled != cur.Disabled {
		action := audit.UserEnabled
		if *p.Disabled {
			action = audit.UserDisabled
		}
		out = append(out, audit.Entry{Action: action, TargetID: cur.ID})
	}
	if p.Password != nil {
		out = append(out, audit.Entry{Action: audit.UserPasswordReset, TargetID: cur.ID})
	}
	return out
}

// Delete removes a user and its sessions.
func (a *Accounts) Delete(ctx context.Context, id string) error {
	ctx = audit.Attach(ctx, audit.Entry{Action: audit.UserDeleted, TargetID: id})
	if err := a.o.Users.Delete(ctx, id); err != nil {
		return err
	}
	a.o.Logger.InfoContext(ctx, "user deleted", "user_id", id)
	return nil
}

// Get returns one user.
func (a *Accounts) Get(ctx context.Context, id string) (store.User, error) {
	return a.o.Users.Get(ctx, id)
}

// List returns up to limit users after the username after.
func (a *Accounts) List(ctx context.Context, after string, limit int) ([]store.User, error) {
	return a.o.Users.List(ctx, after, limit)
}

// ResetPassword gives the user a new random password and ends all its
// sessions. It is the recovery path for someone who controls the
// installation (dashboard admin reset-password) and is never served over
// HTTP. The password is returned once and stored only as a hash.
func (a *Accounts) ResetPassword(ctx context.Context, username string) (string, store.User, error) {
	cred, err := a.o.Users.Credential(ctx, username)
	if err != nil {
		return "", store.User{}, err
	}
	password := randomPassword()
	hash, err := a.o.Hasher.Hash(password)
	if err != nil {
		return "", store.User{}, fmt.Errorf("identity: hash password: %w", err)
	}
	u, err := a.o.Users.Update(ctx, cred.User.ID, store.UserPatch{PasswordHash: &hash})
	if err != nil {
		return "", store.User{}, err
	}
	return password, u, nil
}

// Service is everything the API needs for accounts and sessions.
type Service struct {
	Login    *Login
	Accounts *Accounts
	Sessions *session.Manager
	Tokens   *token.Service
	// Access holds each user's agents and grants (T09.6).
	Access store.Access
	// OIDC is OpenID Connect sign-in; nil when no provider is
	// configured.
	OIDC *OIDC

	// forwarded names the user a trusted proxy signed in, when
	// DASHBOARD_FORWARDED_USER_HEADER is set; users finds that user.
	forwarded proxyheaders.ForwardedUser
	users     store.Users

	// Audit records refused sign-ins; changes are recorded with their
	// writes.
	Audit *audit.Recorder
}

// Authenticate implements auth.Authenticator: an API token when the
// request carries one, otherwise the session cookie, otherwise the user a
// trusted proxy names in the forwarded user header, when one is
// configured. A request with a token is decided by the token alone, so a
// bad token is never rescued by a cookie or a forwarded name. Basic Auth
// and Pangolin access tokens are never an identity.
func (s *Service) Authenticate(r *http.Request) (auth.Principal, error) {
	if token.Present(r) {
		return s.Tokens.Authenticate(r)
	}
	p, err := s.Sessions.Authenticate(r)
	if err == nil || !s.forwarded.Enabled() || !errors.Is(err, auth.ErrUnauthenticated) {
		return p, err
	}
	name, ok := s.forwarded.User(r)
	if !ok {
		return p, err
	}
	return s.forwardedPrincipal(r, name)
}

// ErrForwardedUserUnknown means a trusted proxy named a user that does not
// exist here or is disabled. Accounts are never created from the header.
var ErrForwardedUserUnknown = fmt.Errorf("%w: the forwarded user is not an enabled local user", auth.ErrUnauthenticated)

// forwardedPrincipal is the enabled local user with the forwarded name.
// It carries no session, so session-only operations (tokens, password,
// authenticator) stay closed to it.
func (s *Service) forwardedPrincipal(r *http.Request, name string) (auth.Principal, error) {
	cred, err := s.users.Credential(r.Context(), name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return auth.Principal{}, ErrForwardedUserUnknown
	case err != nil:
		return auth.Principal{}, err
	case cred.User.Disabled:
		return auth.Principal{}, ErrForwardedUserUnknown
	}
	u := cred.User
	return auth.Principal{ID: u.ID, Username: u.Username, Role: u.Role}, nil
}

// ServiceOptions are what NewService needs.
type ServiceOptions struct {
	Store   store.Store
	Session session.Options // Store is filled in from Store
	Hasher  PasswordHasher  // nil means NewArgon2id
	Logger  *slog.Logger
	// Limits for sign-in; zero values mean the defaults.
	ClientLimit  Limit
	AccountLimit Limit
	// AgentKnown reports whether an agent exists, to check the agents a
	// new API token is limited to; nil accepts any ID.
	AgentKnown func(ctx context.Context, id string) (bool, error)
	// Key encrypts authenticator secrets; nil means none can be stored,
	// and accounts that have one can sign in only with a recovery code.
	Key *SecretKey
	// ForwardedUser, when enabled, accepts the user a trusted proxy names
	// in a header (DASHBOARD_FORWARDED_USER_HEADER) for requests with no
	// token and no session.
	ForwardedUser proxyheaders.ForwardedUser
}

// NewService wires sign-in, account operations and sessions over one
// store with one hasher.
func NewService(o ServiceOptions) (*Service, error) {
	if o.Store == nil {
		return nil, errors.New("identity: the account service needs a store")
	}
	if o.Hasher == nil {
		o.Hasher = NewArgon2id()
	}
	so := o.Session
	so.Store = o.Store.Sessions()
	sessions := session.New(so)
	recorder := audit.NewRecorder(o.Store.Audit(), audit.RecorderOptions{Logger: o.Logger, Now: so.Now})
	login, err := NewLogin(LoginOptions{
		Users: o.Store.Users(), Sessions: sessions, Hasher: o.Hasher, Logger: o.Logger,
		ClientLimit: o.ClientLimit, AccountLimit: o.AccountLimit, Now: so.Now,
		Factors: o.Store.SecondFactors(), Key: o.Key, Audit: recorder,
	})
	if err != nil {
		return nil, err
	}
	return &Service{
		Login:    login,
		Accounts: NewAccounts(AccountsOptions{Users: o.Store.Users(), Hasher: o.Hasher, Logger: o.Logger}),
		Sessions: sessions,
		Tokens: token.New(token.Options{
			Store: o.Store.APITokens(), Policy: policy.StoreSource{Access: o.Store.Access()}, AgentKnown: o.AgentKnown, Now: so.Now,
		}),
		Access:    o.Store.Access(),
		forwarded: o.ForwardedUser,
		users:     o.Store.Users(),
		Audit:     recorder,
	}, nil
}

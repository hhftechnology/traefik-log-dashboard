package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/token"
)

// AccountsOptions are what NewAccounts needs.
type AccountsOptions struct {
	Users store.Users
	// Bus receives a revocation when a change ends a user's sessions or
	// tokens, so open streams end; nil publishes nothing.
	Bus *session.Bus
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

// Update changes a user.
func (a *Accounts) Update(ctx context.Context, id string, p AccountPatch) (store.User, error) {
	sp := store.UserPatch{SetDisplayName: p.SetDisplayName, DisplayName: p.DisplayName, Role: p.Role, Disabled: p.Disabled}
	if p.Password != nil {
		if err := CheckPassword(*p.Password, false); err != nil {
			return store.User{}, err
		}
		hash, err := a.o.Hasher.Hash(*p.Password)
		if err != nil {
			return store.User{}, fmt.Errorf("identity: hash password: %w", err)
		}
		sp.PasswordHash = &hash
	}
	cur, err := a.o.Users.Get(ctx, id)
	if err != nil {
		return store.User{}, err
	}
	u, err := a.o.Users.Update(ctx, id, sp)
	if err != nil {
		return store.User{}, err
	}
	a.publish(id, store.PlanUserChange(cur, sp))
	a.o.Logger.InfoContext(ctx, "user changed", "user_id", u.ID, "role", u.Role, "disabled", u.Disabled,
		"password_reset", p.Password != nil)
	return u, nil
}

// Delete removes a user and its sessions.
func (a *Accounts) Delete(ctx context.Context, id string) error {
	if err := a.o.Users.Delete(ctx, id); err != nil {
		return err
	}
	a.o.Bus.Publish(session.Event{Kind: session.UserDisabled, UserID: id})
	a.o.Logger.InfoContext(ctx, "user deleted", "user_id", id)
	return nil
}

// publish tells open streams about what a user change ended.
func (a *Accounts) publish(id string, ch store.UserChange) {
	switch {
	case ch.RevokeTokens:
		a.o.Bus.Publish(session.Event{Kind: session.UserDisabled, UserID: id})
	case ch.RevokeSessions:
		a.o.Bus.Publish(session.Event{Kind: session.SessionRevoked, UserID: id})
	}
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
	a.o.Bus.Publish(session.Event{Kind: session.SessionRevoked, UserID: u.ID})
	return password, u, nil
}

// Service is everything the API needs for accounts and sessions.
type Service struct {
	Login    *Login
	Accounts *Accounts
	Sessions *session.Manager
	Tokens   *token.Service
	// Bus carries every revocation the service makes to open streams.
	Bus *session.Bus
}

// Authenticate implements auth.Authenticator: an API token when the
// request carries one, otherwise the session cookie. A request with a
// token is decided by the token alone, so a bad token is never rescued by
// a cookie.
func (s *Service) Authenticate(r *http.Request) (auth.Principal, error) {
	if token.Present(r) {
		return s.Tokens.Authenticate(r)
	}
	return s.Sessions.Authenticate(r)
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
	bus := session.NewBus()
	so := o.Session
	so.Store = o.Store.Sessions()
	so.Bus = bus
	sessions := session.New(so)
	login, err := NewLogin(LoginOptions{
		Users: o.Store.Users(), Sessions: sessions, Hasher: o.Hasher, Logger: o.Logger,
		ClientLimit: o.ClientLimit, AccountLimit: o.AccountLimit, Now: so.Now,
	})
	if err != nil {
		return nil, err
	}
	return &Service{
		Login:    login,
		Accounts: NewAccounts(AccountsOptions{Users: o.Store.Users(), Bus: bus, Hasher: o.Hasher, Logger: o.Logger}),
		Sessions: sessions,
		Tokens: token.New(token.Options{
			Store: o.Store.APITokens(), Permissions: Permissions, AgentKnown: o.AgentKnown, Bus: bus, Now: so.Now,
		}),
		Bus: bus,
	}, nil
}

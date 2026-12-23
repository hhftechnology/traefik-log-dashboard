// Package session keeps signed-in users' server-side sessions. A session's
// secret lives only in the browser's cookie; the store keeps its SHA-256,
// so a copy of the database can't be used to sign in. Each session ends
// after an idle time without use or at an absolute age, whichever comes
// first, and can be revoked at any time.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Defaults for the configured timeouts.
const (
	DefaultIdleTimeout = 12 * time.Hour
	DefaultMaxAge      = 30 * 24 * time.Hour
)

const (
	// secretBytes is the session secret's entropy: 256 bits.
	secretBytes = 32
	// secretLen is the length of its base64url text.
	secretLen = 43
	// touchEvery bounds last-seen writes to one a minute per session.
	touchEvery = time.Minute
	// maxUserAgent is the contract's limit on a stored user agent.
	maxUserAgent = 256
)

// ErrNoSession means the request carries no live session: no cookie, an
// unknown or revoked secret, an expired session or a disabled user.
var ErrNoSession = fmt.Errorf("%w: no live session", auth.ErrUnauthenticated)

// Options are what New needs.
type Options struct {
	Store store.Sessions
	// IdleTimeout ends a session not used for this long; zero means
	// DefaultIdleTimeout.
	IdleTimeout time.Duration
	// MaxAge ends a session this long after sign-in whatever its use;
	// zero means DefaultMaxAge.
	MaxAge time.Duration
	Cookie CookieOptions
	// Bus receives a revocation for each session ended here, so open
	// streams on it end; nil publishes nothing.
	Bus *Bus
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// Manager issues, resolves and revokes sessions. It is safe for
// concurrent use.
type Manager struct {
	store   store.Sessions
	idle    time.Duration
	maxAge  time.Duration
	cookies CookieOptions
	bus     *Bus
	now     func() time.Time
}

// New returns a Manager over o.Store.
func New(o Options) *Manager {
	m := &Manager{store: o.Store, idle: o.IdleTimeout, maxAge: o.MaxAge, cookies: o.Cookie, bus: o.Bus, now: o.Now}
	if m.idle <= 0 {
		m.idle = DefaultIdleTimeout
	}
	if m.maxAge <= 0 {
		m.maxAge = DefaultMaxAge
	}
	if m.idle > m.maxAge {
		m.idle = m.maxAge
	}
	if m.now == nil {
		m.now = time.Now
	}
	return m
}

// Hash is the form a secret is stored and looked up in: the hex SHA-256.
func Hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func newSecret() string {
	var b [secretBytes]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// wellFormed reports whether s could be a secret Issue made, so junk is
// refused without a store lookup.
func wellFormed(s string) bool {
	if len(s) != secretLen {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil
}

// Meta describes the client a session is issued to.
type Meta struct {
	// IPPrefix is the client's network, such as 192.0.2.0/24, never its
	// full address.
	IPPrefix  string
	UserAgent string
}

// Issue starts a session for userID and returns its secret, for the
// cookie only.
func (m *Manager) Issue(ctx context.Context, userID string, meta Meta) (string, store.Session, error) {
	secret := newSecret()
	now := m.now().UTC()
	s, err := m.store.Create(ctx, store.NewSession{
		IDHash:            Hash(secret),
		UserID:            userID,
		Kind:              store.SessionWeb,
		CreatedAt:         now,
		IdleExpiresAt:     now.Add(m.idle),
		AbsoluteExpiresAt: now.Add(m.maxAge),
		IPPrefix:          meta.IPPrefix,
		UserAgent:         cut(meta.UserAgent, maxUserAgent),
	})
	if err != nil {
		return "", store.Session{}, err
	}
	return secret, s, nil
}

// cut shortens s to at most n runes. Converting to runes also replaces
// invalid UTF-8, so the result is always valid.
func cut(s string, n int) string {
	if utf8.ValidString(s) && utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// Resolve returns the live session with this secret and its user. Use of
// a session moves its idle expiry forward, written at most once a minute.
// It returns ErrNoSession for any session that can't be used.
func (m *Manager) Resolve(ctx context.Context, secret string) (store.Session, store.User, error) {
	if !wellFormed(secret) {
		return store.Session{}, store.User{}, ErrNoSession
	}
	s, u, err := m.store.Lookup(ctx, Hash(secret))
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, store.User{}, ErrNoSession
	}
	if err != nil {
		return store.Session{}, store.User{}, err
	}
	now := m.now().UTC()
	if !s.Live(now) || u.Disabled {
		return store.Session{}, store.User{}, ErrNoSession
	}
	if now.Sub(s.LastSeenAt) >= touchEvery {
		idle := now.Add(m.idle)
		if idle.After(s.AbsoluteExpiresAt) {
			idle = s.AbsoluteExpiresAt
		}
		err := m.store.Touch(ctx, s.ID, now, idle)
		switch {
		case errors.Is(err, store.ErrNotFound): // revoked meanwhile
			return store.Session{}, store.User{}, ErrNoSession
		case err != nil:
			return store.Session{}, store.User{}, err
		}
		s.LastSeenAt, s.IdleExpiresAt = now.Truncate(time.Microsecond), idle.Truncate(time.Microsecond)
	}
	return s, u, nil
}

// Authenticate implements auth.Authenticator with the session cookie.
func (m *Manager) Authenticate(r *http.Request) (auth.Principal, error) {
	secret, ok := m.cookies.secret(r)
	if !ok {
		return auth.Principal{}, ErrNoSession
	}
	s, u, err := m.Resolve(r.Context(), secret)
	if err != nil {
		return auth.Principal{}, err
	}
	return auth.Principal{ID: u.ID, Username: u.Username, Role: u.Role, SessionID: s.ID}, nil
}

// Previous returns the live session the request already carries, if any,
// so a new sign-in can end it.
func (m *Manager) Previous(r *http.Request) (store.Session, bool) {
	secret, ok := m.cookies.secret(r)
	if !ok {
		return store.Session{}, false
	}
	s, _, err := m.Resolve(r.Context(), secret)
	return s, err == nil
}

// Revoke ends one of the user's sessions and the streams open on it.
func (m *Manager) Revoke(ctx context.Context, userID, id string) error {
	if err := m.store.Revoke(ctx, userID, id, m.now().UTC()); err != nil {
		return err
	}
	m.bus.Publish(Event{Kind: SessionRevoked, UserID: userID, SessionID: id})
	return nil
}

// RevokeOthers ends every session of the user except keep, and the
// streams open on them, and returns how many it ended.
func (m *Manager) RevokeOthers(ctx context.Context, userID, keep string) (int64, error) {
	n, err := m.store.RevokeUser(ctx, userID, keep, m.now().UTC())
	if err != nil {
		return 0, err
	}
	m.bus.Publish(Event{Kind: SessionRevoked, UserID: userID, KeepSessionID: keep})
	return n, nil
}

// Bus returns the bus the manager publishes to, possibly nil.
func (m *Manager) Bus() *Bus { return m.bus }

// List returns the user's live sessions, newest first.
func (m *Manager) List(ctx context.Context, userID string) ([]store.Session, error) {
	return m.store.List(ctx, userID, m.now().UTC())
}

// Prune deletes sessions that ended more than a day ago.
func (m *Manager) Prune(ctx context.Context) (int64, error) {
	return m.store.Prune(ctx, m.now().UTC().Add(-24*time.Hour))
}

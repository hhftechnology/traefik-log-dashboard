package identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// ErrSignInFailed is the one answer to an unknown user, a wrong password
// and a disabled user, so a caller can't tell which it was.
var ErrSignInFailed = errors.New("identity: wrong username or password")

// ErrWrongPassword means the current password given to change it is wrong.
var ErrWrongPassword = errors.New("identity: the current password is wrong")

// Default sign-in limits: 10 attempts a minute per client network and 5 a
// minute per username, each with a burst of the same size.
var (
	DefaultSignInClientLimit  = Limit{Burst: 10, Every: 6 * time.Second}
	DefaultSignInAccountLimit = Limit{Burst: 5, Every: 12 * time.Second}
)

// Progressive delay: from the third failure in a row for one username,
// each failed answer waits 250 ms, doubling up to 4 s. A success, or 15
// minutes without a failure, starts the count again.
const (
	delayAfter    = 3
	delayBase     = 250 * time.Millisecond
	delayMax      = 4 * time.Second
	failureMemory = 15 * time.Minute
)

// LoginOptions are what NewLogin needs.
type LoginOptions struct {
	Users    store.Users
	Sessions *session.Manager
	// Hasher checks passwords; nil means NewArgon2id. When it is also a
	// Rehasher, a password stored with other settings is rehashed at
	// sign-in.
	Hasher       PasswordHasher
	Logger       *slog.Logger
	ClientLimit  Limit // zero means DefaultSignInClientLimit
	AccountLimit Limit // zero means DefaultSignInAccountLimit
	Now          func() time.Time
	// Sleep waits out the progressive delay; nil means a timer that ends
	// early when ctx does.
	Sleep func(ctx context.Context, d time.Duration)
	// Factors keeps authenticators and recovery codes; nil leaves second
	// factors out (tests of password sign-in only).
	Factors store.SecondFactors
	// Key encrypts authenticator secrets; nil means none can be stored or
	// checked, and sign-in for an account that has one fails closed.
	Key *SecretKey
	// Limits for authenticator and recovery codes; zero values mean
	// DefaultCodeClientLimit and DefaultCodeAccountLimit.
	CodeClientLimit  Limit
	CodeAccountLimit Limit
	// Audit records refused sign-ins; nil records none. Successful
	// sign-ins and changes are recorded with the write they make.
	Audit *audit.Recorder
}

// Login signs users in with a local username and password and changes
// a signed-in user's own password.
type Login struct {
	o           LoginOptions
	dummy       string // a hash checked for unknown users, so they take as long
	client      *limiter
	account     *limiter
	failures    *failures
	codeClient  *limiter
	codeAccount *limiter
	challenges  *challenges
}

// NewLogin prepares sign-in. It hashes one random password, so the check
// for an unknown user costs what the check for a known one does.
func NewLogin(o LoginOptions) (*Login, error) {
	if o.Users == nil || o.Sessions == nil {
		return nil, errors.New("identity: sign-in needs the users and the session manager")
	}
	if o.Hasher == nil {
		o.Hasher = NewArgon2id()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.ClientLimit.Burst <= 0 || o.ClientLimit.Every <= 0 {
		o.ClientLimit = DefaultSignInClientLimit
	}
	if o.AccountLimit.Burst <= 0 || o.AccountLimit.Every <= 0 {
		o.AccountLimit = DefaultSignInAccountLimit
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	if o.CodeClientLimit.Burst <= 0 || o.CodeClientLimit.Every <= 0 {
		o.CodeClientLimit = DefaultCodeClientLimit
	}
	if o.CodeAccountLimit.Burst <= 0 || o.CodeAccountLimit.Every <= 0 {
		o.CodeAccountLimit = DefaultCodeAccountLimit
	}
	dummy, err := o.Hasher.Hash(randomPassword())
	if err != nil {
		return nil, fmt.Errorf("identity: prepare sign-in: %w", err)
	}
	return &Login{o: o, dummy: dummy, client: newLimiter(o.ClientLimit), account: newLimiter(o.AccountLimit),
		failures: &failures{seen: map[string]failure{}}, codeClient: newLimiter(o.CodeClientLimit),
		codeAccount: newLimiter(o.CodeAccountLimit), challenges: newChallenges()}, nil
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// randomPassword returns 24 random bytes as 32 base64url characters.
func randomPassword() string {
	var b [24]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// SignInAttempt is one request to sign in.
type SignInAttempt struct {
	// Client is the caller's network, such as 192.0.2.0/24, for rate
	// limiting and the session record.
	Client    string
	Username  string
	Password  string
	UserAgent string
	// TOTPCode or RecoveryCode, when given, completes sign-in in one step
	// for an account with an authenticator.
	TOTPCode     string
	RecoveryCode string
}

// SignedIn is a successful sign-in. Secret goes in the cookie only.
// When Pending is set, the password was right but the account needs its
// second step: no session exists yet, and Session and Secret are empty.
type SignedIn struct {
	User    store.User
	Session store.Session
	Secret  string
	Pending *Pending
}

// SignIn checks the credentials and starts a session. For an account
// with an authenticator, a right password without a code returns a
// Pending sign-in for CompleteSignIn, and a code given with the password
// is checked at once. It returns a *RateLimitError, ErrSignInFailed,
// ErrSecondFactorFailed, ErrNoSecretKey or a store error. Rate limits are
// checked before any password is hashed.
func (l *Login) SignIn(ctx context.Context, a SignInAttempt) (SignedIn, error) {
	now := l.o.Now()
	if wait := l.client.take(a.Client, now); wait > 0 {
		return SignedIn{}, &RateLimitError{RetryAfter: wait}
	}
	if wait := l.account.take(a.Username, now); wait > 0 {
		return SignedIn{}, &RateLimitError{RetryAfter: wait}
	}
	cred, err := l.o.Users.Credential(ctx, a.Username)
	switch {
	case errors.Is(err, store.ErrNotFound):
		_, _ = l.o.Hasher.Verify(l.dummy, a.Password)
		return SignedIn{}, l.fail(ctx, a, "")
	case err != nil:
		return SignedIn{}, err
	}
	ok, err := l.o.Hasher.Verify(cred.PasswordHash, a.Password)
	if err != nil || !ok || cred.User.Disabled {
		return SignedIn{}, l.fail(ctx, a, cred.User.ID)
	}
	l.failures.reset(a.Username)
	rehash := ""
	if r, isRe := l.o.Hasher.(Rehasher); isRe && r.NeedsRehash(cred.PasswordHash) {
		if rehash, err = l.o.Hasher.Hash(a.Password); err != nil {
			rehash = "" // keep the old hash; sign-in still succeeds
		}
	}
	if cred.User.SecondFactor && l.secondFactorReady() {
		if a.TOTPCode == "" && a.RecoveryCode == "" {
			expires := now.Add(challengeTTL)
			secret, err := l.challenges.add(challenge{userID: cred.User.ID, client: a.Client, rehash: rehash, expires: expires}, now)
			if err != nil {
				return SignedIn{}, err
			}
			l.o.Logger.InfoContext(ctx, "password accepted; second step pending", "user_id", cred.User.ID, "client", a.Client)
			return SignedIn{User: cred.User, Pending: &Pending{Secret: secret, ExpiresAt: expires.UTC().Truncate(time.Millisecond)}}, nil
		}
		if err := l.checkSecondFactor(ctx, cred.User, a.Client, a.TOTPCode, a.RecoveryCode); err != nil {
			if errors.Is(err, ErrSecondFactorFailed) {
				l.o.Logger.InfoContext(ctx, "second sign-in step refused", "client", a.Client)
				l.refused(ctx, cred.User.ID, "second_factor")
			}
			return SignedIn{}, err
		}
		return l.start(ctx, cred.User, a.Client, a.UserAgent, rehash, factorMethod(a.RecoveryCode))
	}
	return l.start(ctx, cred.User, a.Client, a.UserAgent, rehash, "password")
}

// factorMethod names the second factor a sign-in used, for the audit log.
func factorMethod(recovery string) string {
	if recovery != "" {
		return "recovery_code"
	}
	return "totp"
}

// refused records a refused sign-in in the audit log, rate-bounded. The
// target is the account when the username exists; the username itself is
// never recorded.
func (l *Login) refused(ctx context.Context, userID, reason string) {
	l.o.Audit.Failure(ctx, audit.Entry{Action: audit.LoginFailed, Actor: &audit.Actor{Kind: audit.ActorAnonymous},
		TargetID: userID, Details: audit.Details{Reason: reason}})
}

// start records the sign-in and issues the session, once every factor
// the account needs has been checked. method names the last factor, for
// the audit entry stored with the new session.
func (l *Login) start(ctx context.Context, u store.User, client, userAgent, rehash, method string) (SignedIn, error) {
	now := l.o.Now()
	if err := l.o.Users.RecordSignIn(ctx, u.ID, now, rehash); err != nil {
		return SignedIn{}, err
	}
	issue := audit.Attach(ctx, audit.Entry{Action: audit.LoginSucceeded, Actor: audit.User(u.ID), TargetID: u.ID,
		Details: audit.Details{Method: method}})
	secret, s, err := l.o.Sessions.Issue(issue, u.ID, session.Meta{IPPrefix: client, UserAgent: userAgent})
	if err != nil {
		return SignedIn{}, err
	}
	at := now.UTC().Truncate(time.Microsecond)
	u.LastSignInAt = &at
	l.o.Logger.InfoContext(ctx, "signed in", "user_id", u.ID, "session_id", s.ID, "client", client)
	return SignedIn{User: u, Session: s, Secret: secret}, nil
}

// fail counts a failure, waits the progressive delay and returns the one
// failure answer. The log names the client only: a username next to a
// failure would tell whoever reads the log which usernames exist.
func (l *Login) fail(ctx context.Context, a SignInAttempt, userID string) error {
	l.refused(ctx, userID, "credentials")
	if d := l.failures.add(a.Username, l.o.Now()); d > 0 {
		l.o.Sleep(ctx, d)
	}
	l.o.Logger.InfoContext(ctx, "sign-in refused", "client", a.Client)
	return ErrSignInFailed
}

// ChangePassword sets a signed-in user's new password after checking the
// current one, and ends the user's other sessions; sessionID, the one
// the request came with, stays. Wrong current passwords count against the
// same limits as sign-in. It returns a *RateLimitError, ErrWrongPassword,
// an error wrapping ErrInvalidInput or a store error.
func (l *Login) ChangePassword(ctx context.Context, userID, sessionID, client, current, next string) error {
	now := l.o.Now()
	if wait := l.client.take(client, now); wait > 0 {
		return &RateLimitError{RetryAfter: wait}
	}
	if wait := l.account.take("\x00id:"+userID, now); wait > 0 {
		return &RateLimitError{RetryAfter: wait}
	}
	cred, err := l.o.Users.CredentialByID(ctx, userID)
	if err != nil {
		return err
	}
	if ok, err := l.o.Hasher.Verify(cred.PasswordHash, current); err != nil || !ok {
		return ErrWrongPassword
	}
	if err := CheckPassword(next, cred.User.SecondFactor); err != nil {
		return err
	}
	hash, err := l.o.Hasher.Hash(next)
	if err != nil {
		return fmt.Errorf("identity: hash password: %w", err)
	}
	ctx = audit.Attach(ctx, audit.Entry{Action: audit.PasswordChanged, Actor: audit.User(userID), TargetID: userID})
	if _, err := l.o.Users.Update(ctx, userID, store.UserPatch{PasswordHash: &hash, KeepSessionID: sessionID}); err != nil {
		return err
	}
	l.o.Logger.InfoContext(ctx, "password changed; other sessions ended", "user_id", userID)
	return nil
}

// failures counts consecutive failed sign-ins per username. It holds at
// most maxLimiterKeys names; past that, new names go uncounted and only
// the rate limits apply to them.
type failures struct {
	mu   sync.Mutex
	seen map[string]failure
}

type failure struct {
	n    int
	last time.Time
}

// add counts one failure and returns the delay it earns.
func (f *failures) add(key string, now time.Time) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.seen[key]
	if !ok && len(f.seen) >= maxLimiterKeys {
		for k, v := range f.seen {
			if now.Sub(v.last) > failureMemory {
				delete(f.seen, k)
			}
		}
		if len(f.seen) >= maxLimiterKeys {
			return 0
		}
	}
	if now.Sub(c.last) > failureMemory {
		c.n = 0
	}
	c.n++
	c.last = now
	f.seen[key] = c
	if c.n < delayAfter {
		return 0
	}
	d := delayBase << min(c.n-delayAfter, 5)
	return min(d, delayMax)
}

func (f *failures) reset(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.seen, key)
}

package identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Second-factor errors. None of their texts holds a code or a secret.
var (
	// ErrSecondFactorFailed means the authenticator or recovery code is
	// wrong, already used, or missing where one is needed.
	ErrSecondFactorFailed = errors.New("identity: the authenticator or recovery code is wrong")
	// ErrChallengeInvalid means the sign-in waiting for its second step is
	// unknown, used, expired, or was started from another network.
	ErrChallengeInvalid = errors.New("identity: the sign-in expired; start again")
	// ErrNoEnrollment means the account has no authenticator, or no
	// enrollment waiting for confirmation, for the operation asked.
	ErrNoEnrollment = errors.New("identity: no authenticator enrollment for this operation")
	// ErrEnrollmentChanged means another enrollment started while this
	// one was being confirmed.
	ErrEnrollmentChanged = errors.New("identity: another authenticator enrollment started")
	// ErrPasswordNeedsSecondFactor means the password is long enough only
	// for an account with an authenticator, so the authenticator can't be
	// removed until the password is changed.
	ErrPasswordNeedsSecondFactor = fmt.Errorf("%w: the password is too short for an account without an authenticator", ErrInvalidInput)
)

// Default limits on code attempts: 10 a minute per client network and 5
// every two and a half minutes per account, so guessing a 6-digit code
// would take months.
var (
	DefaultCodeClientLimit  = Limit{Burst: 10, Every: 6 * time.Second}
	DefaultCodeAccountLimit = Limit{Burst: 5, Every: 30 * time.Second}
)

const (
	// challengeTTL is how long a sign-in waits for its second step.
	challengeTTL = 5 * time.Minute
	// challengeTries is how many wrong codes end a waiting sign-in.
	challengeTries = 5
	// enrollmentTTL is how long an enrollment waits for confirmation.
	enrollmentTTL = 30 * time.Minute
)

// Pending is a sign-in whose password was right and that waits for an
// authenticator or recovery code. Secret goes in the challenge cookie
// only.
type Pending struct {
	Secret    string
	ExpiresAt time.Time
}

// SecondStep completes a pending sign-in with one code.
type SecondStep struct {
	Challenge    string
	Client       string
	UserAgent    string
	TOTPCode     string
	RecoveryCode string
}

// challenges keeps sign-ins waiting for their second step, in memory:
// they live five minutes, and a restart only means signing in again.
// Only the hash of each secret is kept.
type challenges struct {
	mu sync.Mutex
	m  map[string]challenge
}

type challenge struct {
	userID   string
	client   string
	rehash   string
	expires  time.Time
	failures int
}

func newChallenges() *challenges { return &challenges{m: map[string]challenge{}} }

// add starts a challenge and returns its secret. When the table is full
// of live challenges, it returns a *RateLimitError.
func (c *challenges) add(ch challenge, now time.Time) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= maxLimiterKeys {
		for k, v := range c.m {
			if !now.Before(v.expires) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= maxLimiterKeys {
			return "", &RateLimitError{RetryAfter: challengeTTL}
		}
	}
	var b [32]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	secret := base64.RawURLEncoding.EncodeToString(b[:])
	c.m[session.Hash(secret)] = ch
	return secret, nil
}

// claim takes the challenge out of the table, so only one request can
// complete it. It reports false for an unknown or expired challenge and
// for one started from another client network.
func (c *challenges) claim(secret, client string, now time.Time) (challenge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := session.Hash(secret)
	ch, ok := c.m[key]
	if !ok {
		return challenge{}, false
	}
	delete(c.m, key)
	if !now.Before(ch.expires) || ch.client != client {
		return challenge{}, false
	}
	return ch, true
}

// giveBack returns a claimed challenge after a failed attempt; counted
// failures end it at challengeTries.
func (c *challenges) giveBack(secret string, ch challenge, counted bool) {
	if counted {
		ch.failures++
		if ch.failures >= challengeTries {
			return
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[session.Hash(secret)] = ch
}

// secondFactorReady reports whether this Login can check second factors.
func (l *Login) secondFactorReady() bool { return l.o.Factors != nil }

// openSecret decrypts a stored secret with the loaded key, which must be
// the one it was stored under.
func (l *Login) openSecret(ciphertext, keyID, userID string) ([]byte, error) {
	if l.o.Key == nil || keyID != l.o.Key.ID() {
		return nil, ErrNoSecretKey
	}
	secret, err := l.o.Key.Open(ciphertext, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoSecretKey, err)
	}
	return secret, nil
}

// takeCode spends one code attempt for the client and the account.
func (l *Login) takeCode(client, userID string, now time.Time) error {
	if wait := l.codeClient.take(client, now); wait > 0 {
		return &RateLimitError{RetryAfter: wait}
	}
	if wait := l.codeAccount.take(userID, now); wait > 0 {
		return &RateLimitError{RetryAfter: wait}
	}
	return nil
}

// checkSecondFactor checks one code for u: a recovery code when one is
// given, otherwise an authenticator code. A recovery code is used up; an
// authenticator code's time step is recorded so it can't be replayed. It
// returns a *RateLimitError, ErrSecondFactorFailed, ErrNoSecretKey or a
// store error.
func (l *Login) checkSecondFactor(ctx context.Context, u store.User, client, totp, recovery string) error {
	now := l.o.Now()
	if err := l.takeCode(client, u.ID, now); err != nil {
		return err
	}
	if recovery != "" {
		code, ok := normalizeRecoveryCode(recovery)
		if !ok {
			return ErrSecondFactorFailed
		}
		used := audit.Attach(ctx, audit.Entry{Action: audit.RecoveryCodeUsed, Actor: audit.User(u.ID), TargetID: u.ID})
		err := l.o.Factors.UseRecoveryCode(used, u.ID, recoveryHash(code), now)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return ErrSecondFactorFailed
		case err != nil:
			return err
		}
		l.o.Logger.WarnContext(ctx, "recovery code used", "user_id", u.ID, "client", client)
		return nil
	}
	if !wellFormedCode(totp) {
		return ErrSecondFactorFailed
	}
	rec, err := l.o.Factors.TOTP(ctx, u.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrSecondFactorFailed
	case err != nil:
		return err
	case !rec.Confirmed():
		return ErrSecondFactorFailed
	}
	secret, err := l.openSecret(rec.SecretCiphertext, rec.KeyID, u.ID)
	if err != nil {
		return err
	}
	step, ok := matchTOTP(secret, totp, now)
	if !ok || step <= rec.LastStep {
		return ErrSecondFactorFailed
	}
	err = l.o.Factors.AcceptTOTPStep(ctx, u.ID, step)
	switch {
	case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotFound):
		return ErrSecondFactorFailed
	case err != nil:
		return err
	}
	return nil
}

// CompleteSignIn finishes a sign-in that waits for its second step and
// starts the session. The challenge is single-use: it ends with success,
// with challengeTries wrong codes, or after five minutes. It returns a
// *RateLimitError, ErrChallengeInvalid, ErrSecondFactorFailed,
// ErrNoSecretKey or a store error.
func (l *Login) CompleteSignIn(ctx context.Context, st SecondStep) (SignedIn, error) {
	if !l.secondFactorReady() {
		return SignedIn{}, ErrChallengeInvalid
	}
	ch, ok := l.challenges.claim(st.Challenge, st.Client, l.o.Now())
	if !ok {
		return SignedIn{}, ErrChallengeInvalid
	}
	cred, err := l.o.Users.CredentialByID(ctx, ch.userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return SignedIn{}, ErrChallengeInvalid
	case err != nil:
		l.challenges.giveBack(st.Challenge, ch, false)
		return SignedIn{}, err
	case cred.User.Disabled || !cred.User.SecondFactor:
		// Disabled, or the authenticator was removed meanwhile: the
		// password has to be checked again under the new state.
		return SignedIn{}, ErrChallengeInvalid
	}
	if err := l.checkSecondFactor(ctx, cred.User, st.Client, st.TOTPCode, st.RecoveryCode); err != nil {
		var limited *RateLimitError
		counted := errors.Is(err, ErrSecondFactorFailed) || errors.As(err, &limited)
		l.challenges.giveBack(st.Challenge, ch, counted)
		if counted {
			l.o.Logger.InfoContext(ctx, "second sign-in step refused", "client", st.Client)
		}
		if errors.Is(err, ErrSecondFactorFailed) {
			l.refused(ctx, cred.User.ID, "second_factor")
		}
		return SignedIn{}, err
	}
	return l.start(ctx, cred.User, st.Client, st.UserAgent, ch.rehash, factorMethod(st.RecoveryCode))
}

// TOTPStatus is what an account shows about its second factor.
type TOTPStatus struct {
	Enabled            bool
	ConfirmedAt        *time.Time
	EnrollmentPending  bool
	RecoveryCodesLeft  int
	RecoveryCodeUsedAt *time.Time
}

// SecondFactorStatus returns the account's authenticator state.
func (l *Login) SecondFactorStatus(ctx context.Context, userID string) (TOTPStatus, error) {
	if !l.secondFactorReady() {
		return TOTPStatus{}, nil
	}
	rec, err := l.o.Factors.TOTP(ctx, userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return TOTPStatus{}, nil
	case err != nil:
		return TOTPStatus{}, err
	}
	st := TOTPStatus{Enabled: rec.Confirmed(), RecoveryCodeUsedAt: rec.RecoveryCodeUsedAt,
		EnrollmentPending: rec.PendingCreatedAt != nil && l.o.Now().Before(rec.PendingCreatedAt.Add(enrollmentTTL))}
	if st.Enabled {
		st.ConfirmedAt = rec.ConfirmedAt
		if st.RecoveryCodesLeft, err = l.o.Factors.RecoveryCodesLeft(ctx, userID); err != nil {
			return TOTPStatus{}, err
		}
	}
	return st, nil
}

// Enrollment is a new authenticator secret, shown once: as base32 text
// to type in, and as the otpauth URI a QR code carries.
type Enrollment struct {
	Secret    string
	URI       string
	ExpiresAt time.Time
}

// checkOwnPassword spends a password attempt for the client and the
// account and checks the user's password, as ChangePassword does.
func (l *Login) checkOwnPassword(ctx context.Context, userID, client, password string) (store.UserCredential, error) {
	now := l.o.Now()
	if wait := l.client.take(client, now); wait > 0 {
		return store.UserCredential{}, &RateLimitError{RetryAfter: wait}
	}
	if wait := l.account.take("\x00id:"+userID, now); wait > 0 {
		return store.UserCredential{}, &RateLimitError{RetryAfter: wait}
	}
	cred, err := l.o.Users.CredentialByID(ctx, userID)
	if err != nil {
		return store.UserCredential{}, err
	}
	if ok, err := l.o.Hasher.Verify(cred.PasswordHash, password); err != nil || !ok {
		return store.UserCredential{}, ErrWrongPassword
	}
	return cred, nil
}

// BeginTOTP starts enrolling an authenticator after checking the user's
// password. A confirmed authenticator stays in use until the new one is
// confirmed. It returns ErrNoSecretKey when secrets can't be encrypted,
// a *RateLimitError, ErrWrongPassword or a store error.
func (l *Login) BeginTOTP(ctx context.Context, userID, client, password string) (Enrollment, error) {
	if !l.secondFactorReady() || l.o.Key == nil {
		return Enrollment{}, ErrNoSecretKey
	}
	cred, err := l.checkOwnPassword(ctx, userID, client, password)
	if err != nil {
		return Enrollment{}, err
	}
	now := l.o.Now()
	secret := newTOTPSecret()
	if err := l.o.Factors.BeginTOTP(ctx, userID, l.o.Key.Seal(secret, userID), l.o.Key.ID(), now); err != nil {
		return Enrollment{}, err
	}
	l.o.Logger.InfoContext(ctx, "authenticator enrollment started", "user_id", userID)
	return Enrollment{Secret: totpEncoding.EncodeToString(secret), URI: otpauthURI(cred.User.Username, secret),
		ExpiresAt: now.Add(enrollmentTTL).UTC().Truncate(time.Millisecond)}, nil
}

// ConfirmTOTP checks one code from the authenticator being enrolled and
// makes it the account's second factor. It returns the new recovery
// codes, to show once; earlier codes stop working. The user's other
// sessions end, sessionID's stays. It returns ErrNoEnrollment,
// ErrSecondFactorFailed, ErrEnrollmentChanged, ErrNoSecretKey, a
// *RateLimitError or a store error.
func (l *Login) ConfirmTOTP(ctx context.Context, userID, sessionID, client, code string) ([]string, error) {
	if !l.secondFactorReady() {
		return nil, ErrNoEnrollment
	}
	now := l.o.Now()
	if err := l.takeCode(client, userID, now); err != nil {
		return nil, err
	}
	rec, err := l.o.Factors.TOTP(ctx, userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, ErrNoEnrollment
	case err != nil:
		return nil, err
	case rec.PendingCreatedAt == nil || !now.Before(rec.PendingCreatedAt.Add(enrollmentTTL)):
		return nil, ErrNoEnrollment
	}
	secret, err := l.openSecret(rec.PendingCiphertext, rec.PendingKeyID, userID)
	if err != nil {
		return nil, err
	}
	step, ok := matchTOTP(secret, code, now)
	if !ok {
		return nil, ErrSecondFactorFailed
	}
	codes, hashes := newRecoveryCodes()
	confirm := audit.Attach(ctx, audit.Entry{Action: audit.TOTPEnrolled, Actor: audit.User(userID), TargetID: userID})
	err = l.o.Factors.ConfirmTOTP(confirm, userID, rec.PendingCiphertext, step, now, hashes)
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, ErrEnrollmentChanged
	case errors.Is(err, store.ErrNotFound):
		return nil, ErrNoEnrollment
	case err != nil:
		return nil, err
	}
	if _, err := l.o.Sessions.RevokeOthers(ctx, userID, sessionID); err != nil {
		return nil, err
	}
	l.o.Logger.InfoContext(ctx, "authenticator confirmed; other sessions ended", "user_id", userID)
	return codes, nil
}

// DisableTOTP removes the user's authenticator and recovery codes. It
// needs the password and, when an authenticator is confirmed, a current
// authenticator or recovery code. The password must then meet the policy
// for an account without a second factor. It returns ErrWrongPassword,
// ErrPasswordNeedsSecondFactor, ErrNoEnrollment, ErrSecondFactorFailed,
// ErrNoSecretKey, a *RateLimitError or a store error.
func (l *Login) DisableTOTP(ctx context.Context, userID, client, password, totp, recovery string) error {
	if !l.secondFactorReady() {
		return ErrNoEnrollment
	}
	cred, err := l.checkOwnPassword(ctx, userID, client, password)
	if err != nil {
		return err
	}
	if _, err := l.o.Factors.TOTP(ctx, userID); errors.Is(err, store.ErrNotFound) {
		return ErrNoEnrollment
	} else if err != nil {
		return err
	}
	if cred.User.SecondFactor {
		if err := CheckPassword(password, false); err != nil {
			return ErrPasswordNeedsSecondFactor
		}
		if err := l.checkSecondFactor(ctx, cred.User, client, totp, recovery); err != nil {
			return err
		}
	}
	disable := audit.Attach(ctx, audit.Entry{Action: audit.TOTPDisabled, Actor: audit.User(userID), TargetID: userID})
	if err := l.o.Factors.DisableTOTP(disable, userID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNoEnrollment
		}
		return err
	}
	l.o.Logger.InfoContext(ctx, "authenticator removed", "user_id", userID)
	return nil
}

// RegenerateRecoveryCodes replaces the user's recovery codes after
// checking a current authenticator code, and returns the new ones to show
// once. It returns ErrNoEnrollment, ErrSecondFactorFailed,
// ErrNoSecretKey, a *RateLimitError or a store error.
func (l *Login) RegenerateRecoveryCodes(ctx context.Context, userID, client, totp string) ([]string, error) {
	if !l.secondFactorReady() {
		return nil, ErrNoEnrollment
	}
	u, err := l.o.Users.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !u.SecondFactor {
		return nil, ErrNoEnrollment
	}
	if err := l.checkSecondFactor(ctx, u, client, totp, ""); err != nil {
		return nil, err
	}
	codes, hashes := newRecoveryCodes()
	replace := audit.Attach(ctx, audit.Entry{Action: audit.RecoveryCodesRegenerated, Actor: audit.User(userID), TargetID: userID})
	if err := l.o.Factors.ReplaceRecoveryCodes(replace, userID, hashes, l.o.Now()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNoEnrollment
		}
		return nil, err
	}
	l.o.Logger.InfoContext(ctx, "recovery codes regenerated", "user_id", userID)
	return codes, nil
}

// ResetSecondFactor is an administrator's removal of another user's
// authenticator and recovery codes, for a user who lost both. Every
// session of that user ends. It returns store.ErrNotFound when the user
// has no enrollment.
func (l *Login) ResetSecondFactor(ctx context.Context, userID string) error {
	if !l.secondFactorReady() {
		return store.ErrNotFound
	}
	// The acting administrator is the caller in ctx.
	reset := audit.Attach(ctx, audit.Entry{Action: audit.TOTPReset, TargetID: userID})
	if err := l.o.Factors.DisableTOTP(reset, userID); err != nil {
		return err
	}
	if _, err := l.o.Sessions.RevokeOthers(ctx, userID, ""); err != nil {
		return err
	}
	l.o.Logger.WarnContext(ctx, "authenticator reset by an administrator; sessions ended", "user_id", userID)
	return nil
}

// SecretKeyReadiness returns the readiness check for the secret key. It
// fails while any stored authenticator secret can't be read with key
// (nil when none loaded), and always when required is true and no key
// loaded, because an operator named a key file. Second factors are never
// skipped for a missing key; this check makes the problem visible.
func SecretKeyReadiness(f store.SecondFactors, key *SecretKey, required bool) func(context.Context) error {
	return func(ctx context.Context) error {
		if key == nil && required {
			return errors.New("secret key: the configured key file can't be used")
		}
		id := ""
		if key != nil {
			id = key.ID()
		}
		n, err := f.SecretsNotUnder(ctx, id)
		switch {
		case err != nil:
			return errors.New(store.PublicMessage(err))
		case n > 0 && key == nil:
			return fmt.Errorf("secret key: missing; %d authenticator secrets can't be read", n)
		case n > 0:
			return fmt.Errorf("secret key: %d authenticator secrets are under another key", n)
		}
		return nil
	}
}

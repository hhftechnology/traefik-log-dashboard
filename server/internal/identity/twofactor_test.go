package identity_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Synthetic credentials: test fixtures, not real secrets.
const (
	factorUser     = "synthetic-factor-user"
	factorPassword = "synthetic-password-0005"
	wrongPassword  = "synthetic-password-0009"
	clientA        = "192.0.2.0/24"
	clientB        = "198.51.100.0/24"
)

// fakeClock is a time source tests move by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type factorSite struct {
	in     *install
	login  *identity.Login
	key    *identity.SecretKey
	clock  *fakeClock
	logs   *bytes.Buffer
	userID string
}

type factorOptions struct {
	noKey     bool
	codeLimit identity.Limit
}

// fastHasher keeps the tests quick; the parameters are not the server's.
var fastHasher = identity.Argon2id{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func newFactorSite(t *testing.T, opts ...factorOptions) *factorSite {
	t.Helper()
	var o factorOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	logs := &bytes.Buffer{}
	in := newInstall(t, installOptions{logs: logs})
	clock := &fakeClock{t: time.Date(2026, 12, 23, 12, 0, 10, 0, time.UTC)}
	var key *identity.SecretKey
	if !o.noKey {
		var err error
		if key, err = identity.LoadSecretKey(identity.SecretKeySource{StateDir: in.state.Dir, MayGenerate: true}); err != nil {
			t.Fatal(err)
		}
	}
	open := identity.Limit{Burst: 1 << 20, Every: time.Millisecond}
	codes := o.codeLimit
	if codes.Burst == 0 {
		codes = open
	}
	login, err := identity.NewLogin(identity.LoginOptions{
		Users:    in.store.Users(),
		Sessions: session.New(session.Options{Store: in.store.Sessions(), Now: clock.now}),
		Hasher:   fastHasher, Logger: logging.New(logs, slog.LevelDebug),
		ClientLimit: open, AccountLimit: open, CodeClientLimit: open, CodeAccountLimit: codes,
		Now: clock.now, Factors: in.store.SecondFactors(), Key: key,
		Sleep: func(context.Context, time.Duration) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	hash, err := fastHasher.Hash(factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	u, err := in.store.Users().Create(context.Background(), store.NewUser{Username: factorUser, Role: store.RoleViewer, PasswordHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	return &factorSite{in: in, login: login, key: key, clock: clock, logs: logs, userID: u.ID}
}

func (f *factorSite) code(t *testing.T, secret []byte) string {
	t.Helper()
	return identity.TOTPCodeAt(secret, f.clock.now())
}

// enroll turns on an authenticator through the account operations and
// returns its secret, the enrollment and the recovery codes.
func (f *factorSite) enroll(t *testing.T) ([]byte, identity.Enrollment, []string) {
	t.Helper()
	ctx := context.Background()
	e, err := f.login.BeginTOTP(ctx, f.userID, clientA, factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := identity.DecodeTOTPSecret(e.Secret)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, f.code(t, secret))
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != store.RecoveryCodeCount {
		t.Fatalf("%d recovery codes, want %d", len(codes), store.RecoveryCodeCount)
	}
	f.clock.add(identity.TOTPPeriod) // the confirming code is now used
	return secret, e, codes
}

func (f *factorSite) signIn(ctx context.Context, client, totp, recovery string) (identity.SignedIn, error) {
	return f.login.SignIn(ctx, identity.SignInAttempt{Client: client, Username: factorUser, Password: factorPassword,
		TOTPCode: totp, RecoveryCode: recovery})
}

func (f *factorSite) sessions(t *testing.T) int {
	t.Helper()
	list, err := f.in.store.Sessions().List(context.Background(), f.userID, f.clock.now())
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func TestLoginRequiresTOTPWhenEnrolled(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	// Enrolled in the store directly, as the brief's reproduction asks.
	secret := []byte("synthetic-secret-01!")
	sf := f.in.store.SecondFactors()
	ct := f.key.Seal(secret, f.userID)
	if err := sf.BeginTOTP(ctx, f.userID, ct, f.key.ID(), f.clock.now()); err != nil {
		t.Fatal(err)
	}
	if err := sf.ConfirmTOTP(ctx, f.userID, ct, 0, f.clock.now(), nil); err != nil {
		t.Fatal(err)
	}

	in, err := f.signIn(ctx, clientA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if in.Pending == nil || in.Secret != "" || in.Session.ID != "" {
		t.Fatalf("password alone = %+v, want a pending second step and no session", in)
	}
	if n := f.sessions(t); n != 0 {
		t.Fatalf("%d sessions after the password alone", n)
	}
	// Wrong code: refused, no session, the challenge still open.
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: "000000"}); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("wrong code = %v", err)
	}
	// Another network can't use the challenge, and that attempt ends it.
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientB, TOTPCode: f.code(t, secret)}); !errors.Is(err, identity.ErrChallengeInvalid) {
		t.Fatalf("other network = %v", err)
	}
	in, err = f.signIn(ctx, clientA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	done, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: f.code(t, secret)})
	if err != nil || done.Secret == "" || done.Session.ID == "" {
		t.Fatalf("second step = %+v, %v", done, err)
	}
	// The challenge is single-use.
	f.clock.add(identity.TOTPPeriod)
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: f.code(t, secret)}); !errors.Is(err, identity.ErrChallengeInvalid) {
		t.Fatalf("reused challenge = %v", err)
	}
	// One request with the code finishes at once.
	if one, err := f.signIn(ctx, clientA, f.code(t, secret), ""); err != nil || one.Pending != nil || one.Secret == "" {
		t.Fatalf("one-step sign-in = %+v, %v", one, err)
	}
	// A challenge expires after five minutes.
	in, err = f.signIn(ctx, clientA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.clock.add(5*time.Minute + time.Second)
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: f.code(t, secret)}); !errors.Is(err, identity.ErrChallengeInvalid) {
		t.Fatalf("expired challenge = %v", err)
	}
	// A wrong password still answers the one failure, before any code.
	if _, err := f.login.SignIn(ctx, identity.SignInAttempt{Client: clientA, Username: factorUser, Password: wrongPassword, TOTPCode: f.code(t, secret)}); !errors.Is(err, identity.ErrSignInFailed) {
		t.Fatalf("wrong password = %v", err)
	}
}

func TestChallengeEndsAfterFiveWrongCodes(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	secret, _, _ := f.enroll(t)
	in, err := f.signIn(ctx, clientA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: "000000"}); !errors.Is(err, identity.ErrSecondFactorFailed) {
			t.Fatalf("wrong code = %v", err)
		}
	}
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: f.code(t, secret)}); !errors.Is(err, identity.ErrChallengeInvalid) {
		t.Fatalf("after five wrong codes = %v", err)
	}
}

func TestTOTPReplayRejected(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	secret, _, _ := f.enroll(t)
	code := f.code(t, secret)
	if _, err := f.signIn(ctx, clientA, code, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.signIn(ctx, clientA, code, ""); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("replayed code = %v", err)
	}
	// The previous step's code is within the skew but older than the one
	// used, so it is refused too.
	f.clock.add(identity.TOTPPeriod)
	prev := identity.TOTPCodeAt(secret, f.clock.now().Add(-2*identity.TOTPPeriod))
	if _, err := f.signIn(ctx, clientA, prev, ""); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("older step's code = %v", err)
	}
	if _, err := f.signIn(ctx, clientA, f.code(t, secret), ""); err != nil {
		t.Fatalf("next step's code = %v", err)
	}
}

func TestEnrollmentRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	e, err := f.login.BeginTOTP(ctx, f.userID, clientA, factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(e.URI, "otpauth://totp/") || len(e.Secret) != 32 {
		t.Fatalf("enrollment = %+v", e)
	}
	if _, err := f.login.BeginTOTP(ctx, f.userID, clientA, wrongPassword); !errors.Is(err, identity.ErrWrongPassword) {
		t.Fatalf("enroll with a wrong password = %v", err)
	}
	// Not confirmed: sign-in needs no code, and the account shows none.
	if in, err := f.signIn(ctx, clientA, "", ""); err != nil || in.Pending != nil {
		t.Fatalf("sign-in before confirmation = %+v, %v", in, err)
	}
	st, err := f.login.SecondFactorStatus(ctx, f.userID)
	if err != nil || st.Enabled || !st.EnrollmentPending {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, "000000"); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("confirm with a wrong code = %v", err)
	}
	// A second enrollment replaces the first pending one.
	e2, err := f.login.BeginTOTP(ctx, f.userID, clientA, factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := identity.DecodeTOTPSecret(e.Secret)
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, f.code(t, first)); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("confirm with the replaced secret = %v", err)
	}
	second, _ := identity.DecodeTOTPSecret(e2.Secret)
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, f.code(t, second)); err != nil {
		t.Fatal(err)
	}
	f.clock.add(identity.TOTPPeriod)
	// Re-enrolling keeps the confirmed authenticator until the new one is
	// confirmed.
	e3, err := f.login.BeginTOTP(ctx, f.userID, clientA, factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.signIn(ctx, clientA, f.code(t, second), ""); err != nil {
		t.Fatalf("old authenticator during re-enrollment = %v", err)
	}
	third, _ := identity.DecodeTOTPSecret(e3.Secret)
	f.clock.add(identity.TOTPPeriod)
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, f.code(t, third)); err != nil {
		t.Fatal(err)
	}
	f.clock.add(identity.TOTPPeriod)
	if _, err := f.signIn(ctx, clientA, f.code(t, second), ""); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("old authenticator after re-enrollment = %v", err)
	}
	// An enrollment not confirmed within 30 minutes is gone.
	e4, err := f.login.BeginTOTP(ctx, f.userID, clientA, factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.add(31 * time.Minute)
	fourth, _ := identity.DecodeTOTPSecret(e4.Secret)
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, "", clientA, f.code(t, fourth)); !errors.Is(err, identity.ErrNoEnrollment) {
		t.Fatalf("confirm after 31 minutes = %v", err)
	}
}

func TestConfirmEndsOtherSessions(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	keep, err := f.signIn(ctx, clientA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.signIn(ctx, clientB, "", ""); err != nil {
		t.Fatal(err)
	}
	e, err := f.login.BeginTOTP(ctx, f.userID, clientA, factorPassword)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := identity.DecodeTOTPSecret(e.Secret)
	if _, err := f.login.ConfirmTOTP(ctx, f.userID, keep.Session.ID, clientA, f.code(t, secret)); err != nil {
		t.Fatal(err)
	}
	list, err := f.in.store.Sessions().List(ctx, f.userID, f.clock.now())
	if err != nil || len(list) != 1 || list[0].ID != keep.Session.ID {
		t.Fatalf("sessions after confirming = %+v, %v; want only the confirming one", list, err)
	}
}

func TestRecoveryCodeSingleUse(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	_, _, codes := f.enroll(t)
	// Typed in capitals with spaces, it still works, once.
	typed := strings.ToUpper(strings.ReplaceAll(codes[0], "-", " "))
	if in, err := f.signIn(ctx, clientA, "", typed); err != nil || in.Secret == "" {
		t.Fatalf("recovery code = %+v, %v", in, err)
	}
	if _, err := f.signIn(ctx, clientA, "", codes[0]); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("reused recovery code = %v", err)
	}
	st, err := f.login.SecondFactorStatus(ctx, f.userID)
	if err != nil || st.RecoveryCodesLeft != store.RecoveryCodeCount-1 || st.RecoveryCodeUsedAt == nil {
		t.Fatalf("status after a recovery code = %+v, %v", st, err)
	}
	// It completes the second step too.
	in, err := f.signIn(ctx, clientA, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, RecoveryCode: codes[1]}); err != nil {
		t.Fatalf("second step with a recovery code = %v", err)
	}
}

func TestRecoveryCodeConcurrentConsumeOneWins(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	_, _, codes := f.enroll(t)
	const callers = 20
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := range callers {
		wg.Go(func() { _, errs[i] = f.signIn(ctx, clientA, "", codes[3]) })
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, identity.ErrSecondFactorFailed):
			t.Fatalf("concurrent use: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d of %d concurrent sign-ins with one recovery code succeeded, want 1", wins, callers)
	}
	if n := f.sessions(t); n != 1 {
		t.Fatalf("%d sessions, want 1", n)
	}
}

func TestRecoveryCodesRegenerateInvalidatesOld(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	secret, _, old := f.enroll(t)
	if _, err := f.login.RegenerateRecoveryCodes(ctx, f.userID, clientA, "000000"); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("regenerate with a wrong code = %v", err)
	}
	fresh, err := f.login.RegenerateRecoveryCodes(ctx, f.userID, clientA, f.code(t, secret))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range old {
		if _, err := f.signIn(ctx, clientA, "", c); !errors.Is(err, identity.ErrSecondFactorFailed) {
			t.Fatalf("old code after regenerate = %v", err)
		}
	}
	if _, err := f.signIn(ctx, clientA, "", fresh[0]); err != nil {
		t.Fatalf("new code = %v", err)
	}
	// A recovery code can't stand in for the authenticator here.
	if _, err := f.login.RegenerateRecoveryCodes(ctx, f.userID, clientA, fresh[1]); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("regenerate with a recovery code = %v", err)
	}
}

func TestTOTPSecretEncryptedAtRest(t *testing.T) {
	f := newFactorSite(t)
	secret, e, codes := f.enroll(t)
	if err := f.in.store.Close(); err != nil { // flush the WAL into the database file
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(f.in.state.Dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	needles := [][]byte{secret, []byte(e.Secret), []byte(strings.ToLower(e.Secret)), []byte("otpauth")}
	for _, c := range codes {
		needles = append(needles, []byte(c), []byte(strings.ReplaceAll(c, "-", "")))
	}
	checked := 0
	for _, name := range files {
		if filepath.Base(name) == identity.SecretKeyFileName {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			continue // a directory
		}
		checked++
		for _, n := range needles {
			if bytes.Contains(b, n) {
				t.Fatalf("%s holds a secret or a recovery code in clear", filepath.Base(name))
			}
		}
	}
	if checked == 0 {
		t.Fatal("no store file was checked")
	}
}

func TestMissingKeyFailsReadiness(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	sf := f.in.store.SecondFactors()
	if err := identity.SecretKeyReadiness(sf, nil, false)(ctx); err != nil {
		t.Fatalf("no key and no secrets: %v", err)
	}
	if err := identity.SecretKeyReadiness(sf, nil, true)(ctx); err == nil {
		t.Fatal("a configured key file that failed passed readiness")
	}
	secret, _, codes := f.enroll(t)
	if err := identity.SecretKeyReadiness(sf, f.key, false)(ctx); err != nil {
		t.Fatalf("the right key: %v", err)
	}
	if err := identity.SecretKeyReadiness(sf, nil, false)(ctx); err == nil {
		t.Fatal("a missing key with an enrolled user passed readiness")
	}
	other, err := identity.LoadSecretKey(identity.SecretKeySource{StateDir: t.TempDir(), MayGenerate: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := identity.SecretKeyReadiness(sf, other, false)(ctx); err == nil {
		t.Fatal("another key passed readiness")
	}
	// The state directory's key is never replaced while secrets exist.
	if err := os.Remove(filepath.Join(f.in.state.Dir, identity.SecretKeyFileName)); err != nil {
		t.Fatal(err)
	}
	n, err := sf.SecretsNotUnder(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.LoadSecretKey(identity.SecretKeySource{StateDir: f.in.state.Dir, MayGenerate: n == 0}); !errors.Is(err, identity.ErrNoSecretKey) {
		t.Fatalf("load with secrets stored and no key = %v", err)
	}
	// Without the key, sign-in fails closed: the password alone never
	// signs in, an authenticator code can't be checked, and a recovery
	// code still works.
	keyless, err := identity.NewLogin(identity.LoginOptions{
		Users: f.in.store.Users(), Sessions: session.New(session.Options{Store: f.in.store.Sessions(), Now: f.clock.now}),
		Hasher: fastHasher, Now: f.clock.now, Factors: sf,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := identity.SignInAttempt{Client: clientA, Username: factorUser, Password: factorPassword}
	if in, err := keyless.SignIn(ctx, attempt); err != nil || in.Pending == nil {
		t.Fatalf("password alone without the key = %+v, %v", in, err)
	}
	attempt.TOTPCode = f.code(t, secret)
	if _, err := keyless.SignIn(ctx, attempt); !errors.Is(err, identity.ErrNoSecretKey) {
		t.Fatalf("authenticator code without the key = %v", err)
	}
	attempt.TOTPCode, attempt.RecoveryCode = "", codes[0]
	if _, err := keyless.SignIn(ctx, attempt); err != nil {
		t.Fatalf("recovery code without the key = %v", err)
	}
	if _, err := keyless.BeginTOTP(ctx, f.userID, clientA, factorPassword); !errors.Is(err, identity.ErrNoSecretKey) {
		t.Fatalf("enroll without the key = %v", err)
	}
}

func TestTOTPRateLimited(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t, factorOptions{codeLimit: identity.Limit{Burst: 3, Every: time.Hour}})
	secret, _, _ := f.enroll(t) // the confirming code spends one
	for range 2 {
		if _, err := f.signIn(ctx, clientA, "000000", ""); !errors.Is(err, identity.ErrSecondFactorFailed) {
			t.Fatalf("wrong code = %v", err)
		}
	}
	var limited *identity.RateLimitError
	if _, err := f.signIn(ctx, clientA, f.code(t, secret), ""); !errors.As(err, &limited) || limited.RetryAfter <= 0 {
		t.Fatalf("code past the limit = %v, want a rate limit", err)
	}
	// The limit is per account: another client network is held too.
	if _, err := f.signIn(ctx, clientB, f.code(t, secret), ""); !errors.As(err, &limited) {
		t.Fatalf("code from another network = %v, want a rate limit", err)
	}
}

func TestDisable2FARequiresCode(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	secret, _, _ := f.enroll(t)
	if err := f.login.DisableTOTP(ctx, f.userID, clientA, factorPassword, "", ""); !errors.Is(err, identity.ErrSecondFactorFailed) {
		t.Fatalf("disable without a code = %v", err)
	}
	if err := f.login.DisableTOTP(ctx, f.userID, clientA, wrongPassword, f.code(t, secret), ""); !errors.Is(err, identity.ErrWrongPassword) {
		t.Fatalf("disable with a wrong password = %v", err)
	}
	// With a short password the authenticator must stay.
	if err := f.login.ChangePassword(ctx, f.userID, "", clientA, factorPassword, "synth-8c"); err != nil {
		t.Fatalf("8-character password with an authenticator = %v", err)
	}
	if err := f.login.DisableTOTP(ctx, f.userID, clientA, "synth-8c", f.code(t, secret), ""); !errors.Is(err, identity.ErrPasswordNeedsSecondFactor) {
		t.Fatalf("disable with a short password = %v", err)
	}
	if err := f.login.ChangePassword(ctx, f.userID, "", clientA, "synth-8c", factorPassword); err != nil {
		t.Fatal(err)
	}
	if err := f.login.DisableTOTP(ctx, f.userID, clientA, factorPassword, f.code(t, secret), ""); err != nil {
		t.Fatal(err)
	}
	if u, _ := f.in.store.Users().Get(ctx, f.userID); u.SecondFactor {
		t.Fatal("the authenticator is still on")
	}
	if in, err := f.signIn(ctx, clientA, "", ""); err != nil || in.Pending != nil {
		t.Fatalf("sign-in after disable = %+v, %v", in, err)
	}
	if err := f.login.DisableTOTP(ctx, f.userID, clientA, factorPassword, "", ""); !errors.Is(err, identity.ErrNoEnrollment) {
		t.Fatalf("disable twice = %v", err)
	}
}

func TestPasswordPolicyFollowsSecondFactor(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	if err := f.login.ChangePassword(ctx, f.userID, "", clientA, factorPassword, "synth-8c"); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("8 characters without an authenticator = %v", err)
	}
	f.enroll(t)
	if err := f.login.ChangePassword(ctx, f.userID, "", clientA, factorPassword, "synth-7"); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("7 characters with an authenticator = %v", err)
	}
	accounts := identity.NewAccounts(identity.AccountsOptions{Users: f.in.store.Users(), Hasher: fastHasher})
	short := "synth-8c"
	if _, err := accounts.Update(ctx, f.userID, identity.AccountPatch{Password: &short}); err != nil {
		t.Fatalf("admin sets 8 characters for a user with an authenticator = %v", err)
	}
}

func TestAdminResetEndsSessions(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	secret, _, _ := f.enroll(t)
	if _, err := f.signIn(ctx, clientA, f.code(t, secret), ""); err != nil {
		t.Fatal(err)
	}
	if err := f.login.ResetSecondFactor(ctx, f.userID); err != nil {
		t.Fatal(err)
	}
	if n := f.sessions(t); n != 0 {
		t.Fatalf("%d sessions after the reset", n)
	}
	if err := f.login.ResetSecondFactor(ctx, f.userID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reset twice = %v", err)
	}
	if in, err := f.signIn(ctx, clientA, "", ""); err != nil || in.Pending != nil {
		t.Fatalf("sign-in after the reset = %+v, %v", in, err)
	}
}

func TestNoTOTPSecretsInLogs(t *testing.T) {
	ctx := context.Background()
	f := newFactorSite(t)
	secret, e, codes := f.enroll(t)
	code := f.code(t, secret)
	_, _ = f.signIn(ctx, clientA, code, "")
	_, _ = f.signIn(ctx, clientA, code, "") // a replay, refused
	_, _ = f.signIn(ctx, clientA, "", codes[0])
	_, _ = f.signIn(ctx, clientA, "", codes[0])
	in, _ := f.signIn(ctx, clientA, "", "")
	_, _ = f.login.CompleteSignIn(ctx, identity.SecondStep{Challenge: in.Pending.Secret, Client: clientA, TOTPCode: "000000"})
	f.clock.add(identity.TOTPPeriod)
	fresh, _ := f.login.RegenerateRecoveryCodes(ctx, f.userID, clientA, f.code(t, secret))
	logs := f.logs.String()
	if !strings.Contains(logs, "recovery code used") {
		t.Fatal("the flow wrote no log lines to check")
	}
	needles := []string{e.Secret, e.URI, "otpauth", code, in.Pending.Secret, factorPassword}
	needles = append(needles, codes...)
	needles = append(needles, fresh...)
	for _, n := range needles {
		if strings.Contains(logs, n) {
			t.Fatalf("the log holds a secret, a code or a password: %q", n)
		}
	}
}

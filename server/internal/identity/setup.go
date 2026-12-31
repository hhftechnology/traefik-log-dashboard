package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// TokenFileName is the generated setup token's file in the state directory.
const TokenFileName = "setup-token"

// Limits on setup input. The token and username limits match the
// contract's SetupRequest; the password follows the password policy
// (CheckPassword), which is stricter than the contract's floor.
const (
	MinTokenLen    = 32
	MaxTokenLen    = 512
	MaxUsernameLen = 128
	MaxPasswordLen = MaxPasswordBytes
)

// Setup errors. Each one names a different answer the API gives.
var (
	// ErrSetupCompleted means the first administrator already exists.
	ErrSetupCompleted = errors.New("identity: setup already completed")
	// ErrSetupToken means the setup token is missing or wrong.
	ErrSetupToken = errors.New("identity: wrong setup token")
	// ErrInvalidInput means a username or password is outside the limits.
	ErrInvalidInput = errors.New("identity: invalid input")
	// ErrTokenFile means the operator's setup token file cannot be used.
	ErrTokenFile = errors.New("identity: unusable setup token file")
)

// RateLimitError means too many setup, sign-in or password attempts;
// retry after RetryAfter.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("identity: too many attempts, retry in %s", e.RetryAfter)
}

// Limit is a token bucket: Burst attempts at once, one more every Every.
type Limit struct {
	Burst int
	Every time.Duration
}

// Default setup attempt limits: 5 a minute per client, 20 a minute in all.
var (
	DefaultClientLimit = Limit{Burst: 5, Every: 12 * time.Second}
	DefaultGlobalLimit = Limit{Burst: 20, Every: 3 * time.Second}
)

// SetupOptions are what NewSetup needs.
type SetupOptions struct {
	// StateDir is the v4 state directory, where the token file is generated.
	StateDir string
	// TokenFile, when set, holds an operator-supplied token
	// (DASHBOARD_SETUP_TOKEN_FILE). No token is generated then, and the
	// file is never changed or removed.
	TokenFile string
	Store     store.Setup
	// Hasher hashes the administrator's password; nil means NewArgon2id.
	Hasher      PasswordHasher
	Logger      *slog.Logger
	ClientLimit Limit // zero means DefaultClientLimit
	GlobalLimit Limit // zero means DefaultGlobalLimit
	Now         func() time.Time
}

// Setup enrolls the first administrator once. Until then the API serves
// nothing protected; the caller must hold the setup token, which only
// someone who controls the installation can read.
type Setup struct {
	o      SetupOptions
	digest [sha256.Size]byte // of the token; the token itself is not kept
	// generated is the token file this process may delete after setup.
	generated string
	done      atomic.Bool
	mu        sync.Mutex // one attempt at a time, so one password hash runs
	client    *limiter
	global    *limiter
}

// NewSetup reads the setup state from the store. Before setup completes it
// loads the operator's token file or, without one, reuses or generates
// <state dir>/setup-token with mode 0600. Only the file's path is logged.
// After setup it generates nothing and removes a leftover generated file.
func NewSetup(ctx context.Context, o SetupOptions) (*Setup, error) {
	if o.Store == nil || o.StateDir == "" {
		return nil, errors.New("identity: setup needs a store and a state directory")
	}
	if o.Hasher == nil {
		o.Hasher = NewArgon2id()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ClientLimit.Burst <= 0 || o.ClientLimit.Every <= 0 {
		o.ClientLimit = DefaultClientLimit
	}
	if o.GlobalLimit.Burst <= 0 || o.GlobalLimit.Every <= 0 {
		o.GlobalLimit = DefaultGlobalLimit
	}
	s := &Setup{o: o, client: newLimiter(o.ClientLimit), global: newLimiter(o.GlobalLimit)}
	generated := filepath.Join(o.StateDir, TokenFileName)
	st, err := o.Store.State(ctx)
	if err != nil {
		return nil, fmt.Errorf("identity: read setup state: %w", err)
	}
	if st.Completed() {
		s.done.Store(true)
		removeToken(o.Logger, generated)
		return s, nil
	}
	var token string
	if o.TokenFile != "" {
		token, err = readToken(o.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("%w %s: %v", ErrTokenFile, o.TokenFile, err)
		}
		o.Logger.Warn("setup required: create the first administrator with the token in the operator's setup token file",
			"setup_file", o.TokenFile)
	} else {
		s.generated = generated
		token, err = loadOrCreateToken(generated)
		if err != nil {
			return nil, fmt.Errorf("identity: setup token: %w", err)
		}
		o.Logger.Warn("setup required: create the first administrator with the token in this file",
			"setup_file", generated)
	}
	s.digest = sha256.Sum256([]byte(token))
	return s, nil
}

// Required reports whether the first administrator is still missing. Once
// setup has completed the answer never changes, so it is kept in memory.
func (s *Setup) Required(ctx context.Context) (bool, error) {
	if s.done.Load() {
		return false, nil
	}
	st, err := s.o.Store.State(ctx)
	if err != nil {
		return false, err
	}
	if st.Completed() {
		s.markDone()
		return false, nil
	}
	return true, nil
}

// Attempt is one request to create the first administrator. Client names
// the caller for rate limiting, such as its address.
type Attempt struct {
	Client   string
	Token    string
	Username string
	Password string
}

// Complete creates the first administrator when the token matches and
// setup has not completed. It returns a *RateLimitError, ErrSetupCompleted,
// ErrSetupToken, an error wrapping ErrInvalidInput, or a store error.
func (s *Setup) Complete(ctx context.Context, a Attempt) (store.User, error) {
	now := s.o.Now()
	if wait := s.client.take(a.Client, now); wait > 0 {
		return store.User{}, &RateLimitError{RetryAfter: wait}
	}
	if wait := s.global.take("", now); wait > 0 {
		return store.User{}, &RateLimitError{RetryAfter: wait}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done.Load() {
		return store.User{}, ErrSetupCompleted
	}
	if !s.tokenMatches(a.Token) {
		return store.User{}, ErrSetupToken
	}
	if err := checkCredentials(a.Username, a.Password); err != nil {
		return store.User{}, err
	}
	if required, err := s.Required(ctx); err != nil {
		return store.User{}, err
	} else if !required {
		return store.User{}, ErrSetupCompleted
	}
	hash, err := s.o.Hasher.Hash(a.Password)
	if err != nil {
		return store.User{}, fmt.Errorf("identity: hash password: %w", err)
	}
	// The new administrator's ID is the target; the store fills it in.
	ctx = audit.Attach(ctx, audit.Entry{Action: audit.SetupCompleted, Actor: &audit.Actor{Kind: audit.ActorSetup}})
	u, err := s.o.Store.Complete(ctx, store.NewAdmin{Username: a.Username, PasswordHash: hash})
	if errors.Is(err, store.ErrConflict) {
		s.markDone()
		return store.User{}, ErrSetupCompleted
	}
	if err != nil {
		return store.User{}, err
	}
	s.markDone()
	s.o.Logger.Info("first administrator created; setup is complete", "user_id", u.ID)
	return u, nil
}

// tokenMatches compares SHA-256 digests in constant time, so neither the
// token's length nor a matching prefix changes how long the check takes.
func (s *Setup) tokenMatches(token string) bool {
	got := sha256.Sum256([]byte(token))
	ok := subtle.ConstantTimeCompare(got[:], s.digest[:]) == 1
	return ok && token != ""
}

// markDone records completion and removes the generated token file. When
// removal fails the stored completion still blocks the token's reuse.
func (s *Setup) markDone() {
	if s.done.Swap(true) {
		return
	}
	if s.generated != "" {
		removeToken(s.o.Logger, s.generated)
	}
}

func checkCredentials(username, password string) error {
	switch n := utf8.RuneCountInString(username); {
	case strings.TrimSpace(username) == "" || n > MaxUsernameLen:
		return fmt.Errorf("%w: username must be 1 to %d characters", ErrInvalidInput, MaxUsernameLen)
	case !utf8.ValidString(username) || !utf8.ValidString(password):
		return fmt.Errorf("%w: username and password must be UTF-8", ErrInvalidInput)
	}
	return CheckPassword(password, false)
}

// readToken reads a token file and trims surrounding white space, so a
// file written with a trailing newline works.
func readToken(path string) (string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the path is the operator's own setting
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if n := len(t); n < MinTokenLen || n > MaxTokenLen {
		return "", fmt.Errorf("the token must be %d to %d characters", MinTokenLen, MaxTokenLen)
	}
	return t, nil
}

// loadOrCreateToken reuses the generated token file when it exists and
// otherwise writes 32 random bytes, base64url-encoded, with mode 0600.
func loadOrCreateToken(path string) (string, error) {
	fi, err := os.Lstat(path)
	switch {
	case err == nil && !fi.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file", path)
	case err == nil:
		if fi.Mode().Perm() != 0o600 {
			if err := os.Chmod(path, 0o600); err != nil {
				return "", err
			}
		}
		return readToken(path)
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	var b [32]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	token := base64.RawURLEncoding.EncodeToString(b[:])
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // path is inside the state directory
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(token + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return token, nil
}

func removeToken(log *slog.Logger, path string) {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Warn("could not remove the used setup token file; setup is complete and the token no longer works",
			"setup_file", path, "err", err)
	}
}

// limiter keeps one token bucket per key. Keys whose bucket has refilled
// are dropped when the map grows, so it stays bounded.
type limiter struct {
	l       Limit
	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

const (
	maxLimiterKeys = 4096
	overflowKey    = "\x00overflow"
)

func newLimiter(l Limit) *limiter { return &limiter{l: l, buckets: map[string]*bucket{}} }

// take spends one attempt for key, or returns how long to wait.
func (x *limiter) take(key string, now time.Time) time.Duration {
	x.mu.Lock()
	defer x.mu.Unlock()
	b, ok := x.buckets[key]
	if !ok {
		if len(x.buckets) >= maxLimiterKeys {
			x.prune(now)
		}
		if len(x.buckets) >= maxLimiterKeys {
			key = overflowKey // too many callers at once share one bucket
			if b, ok = x.buckets[key]; ok {
				return x.spend(b, now)
			}
		}
		b = &bucket{tokens: float64(x.l.Burst), at: now}
		x.buckets[key] = b
	}
	return x.spend(b, now)
}

func (x *limiter) spend(b *bucket, now time.Time) time.Duration {
	b.refill(x.l, now)
	if b.tokens >= 1 {
		b.tokens--
		return 0
	}
	return time.Duration((1 - b.tokens) * float64(x.l.Every))
}

func (b *bucket) refill(l Limit, now time.Time) {
	if el := now.Sub(b.at); el > 0 {
		b.tokens = min(float64(l.Burst), b.tokens+float64(el)/float64(l.Every))
		b.at = now
	}
}

func (x *limiter) prune(now time.Time) {
	for k, b := range x.buckets {
		b.refill(x.l, now)
		if b.tokens >= float64(x.l.Burst) {
			delete(x.buckets, k)
		}
	}
}

package identity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Errors of OpenID Connect sign-in. A callback that fails after its state
// was found still sends the browser back, with the error's code.
var (
	// ErrOIDCUnavailable means the provider's discovery document has not
	// been read yet; local sign-in still works.
	ErrOIDCUnavailable = errors.New("identity: the sign-in provider can't be reached")
	// ErrOIDCState means the callback's state is unknown, used, expired
	// or missing.
	ErrOIDCState = errors.New("identity: unknown, used or expired sign-in state")
	// ErrOIDCDenied means the provider, or the user there, refused.
	ErrOIDCDenied = errors.New("identity: the provider refused the sign-in")
	// ErrOIDCNotLinked means no user is bound to the provider account and
	// automatic accounts are off.
	ErrOIDCNotLinked = errors.New("identity: no account is linked to this provider account")
	// ErrOIDCLinkConflict means the provider account is linked to another
	// user already.
	ErrOIDCLinkConflict = errors.New("identity: the provider account is linked to another user")
	// ErrOIDCFailed covers every other refusal: a token exchange or ID
	// token check that failed, a nonce or browser mismatch, a disabled
	// user.
	ErrOIDCFailed = errors.New("identity: OpenID Connect sign-in failed")
	// ErrAppCode means a mobile app code is unknown, used, expired or
	// does not match the verifier.
	ErrAppCode = errors.New("identity: the app code is not valid")
)

// OIDCErrorCode is the code a refused callback sends back: access_denied,
// not_linked, link_conflict or sign_in_failed.
func OIDCErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrOIDCDenied):
		return "access_denied"
	case errors.Is(err, ErrOIDCNotLinked):
		return "not_linked"
	case errors.Is(err, ErrOIDCLinkConflict):
		return "link_conflict"
	}
	return "sign_in_failed"
}

// FieldError is a start or exchange parameter the server refuses.
type FieldError struct{ Field, Reason string }

func (e *FieldError) Error() string { return "identity: " + e.Field + ": " + e.Reason }

// Is makes a FieldError match ErrInvalidInput.
func (e *FieldError) Is(target error) bool { return target == ErrInvalidInput }

// Lifetimes of the sign-in state.
const (
	// PendingTTL is how long a started sign-in can come back.
	PendingTTL = 10 * time.Minute
	// AppCodeTTL is how long the mobile app has to exchange its code.
	AppCodeTTL = 60 * time.Second
	// pruneEvery is how often expired sign-in state is deleted.
	pruneEvery = 10 * time.Minute
	// providerTimeout bounds one call to the provider.
	providerTimeout = 15 * time.Second
	// maxReturnTo is the longest return path accepted.
	maxReturnTo = 512
)

// noLocalPassword is stored as the password hash of users created by
// OpenID Connect. It is no argon2id hash, so it never verifies: such a
// user has no local password until an administrator sets one.
const noLocalPassword = "!oidc"

// OIDCConfig is the provider and how its accounts map to users.
type OIDCConfig struct {
	Issuer   string
	ClientID string
	// ClientSecret is empty for a public client, which then relies on
	// PKCE alone. It is a credential: never log it.
	ClientSecret string
	// Scopes always include openid.
	Scopes []string
	// GroupsClaim names the ID token claim that lists the user's groups.
	GroupsClaim string
	// RoleMap maps a group to a role. When it is not empty the role is
	// set from the groups at every sign-in: the highest mapped role, or
	// viewer when no group maps.
	RoleMap map[string]string
	// AutoCreate creates a viewer for a provider account no user is
	// bound to. Off, such a sign-in is refused.
	AutoCreate bool
	// RedirectURL is the callback the provider sends the browser to:
	// the public URL followed by /api/v1/auth/oidc/callback.
	RedirectURL string
	// PostLogoutURL is where the provider sends the browser after its
	// sign-out.
	PostLogoutURL string
	// BasePath is where the dashboard is served; return paths must be
	// under it.
	BasePath string
	// MobileRedirects are the app redirects a mobile sign-in may return
	// to, compared exactly.
	MobileRedirects []string
}

// OIDCOptions are what NewOIDC needs.
type OIDCOptions struct {
	Config   OIDCConfig
	Store    store.OIDC
	Users    store.Users
	Sessions *session.Manager
	Logger   *slog.Logger
	// HTTPClient calls the provider; nil means a client with a 15-second
	// timeout.
	HTTPClient *http.Client
	// Now is the clock for the sign-in state and the ID token's expiry;
	// nil means time.Now.
	Now func() time.Time
	// ClientLimit bounds starts, callbacks and exchanges per client
	// network; zero means DefaultSignInClientLimit.
	ClientLimit Limit
	// RetryMin and RetryMax bound the wait between discovery attempts;
	// zero means 1 second and 5 minutes.
	RetryMin, RetryMax time.Duration
	// Audit records refused sign-ins; nil records none.
	Audit *audit.Recorder
}

// OIDC signs users in through an OpenID Connect provider, in the browser
// and for the mobile app, as a relying party with the authorization code
// flow and PKCE. Accounts are bound by issuer and subject, never by
// email. It is safe for concurrent use.
type OIDC struct {
	o     OIDCOptions
	limit *limiter
	mu    sync.RWMutex
	ready *provider
}

// provider is what discovery found.
type provider struct {
	oauth      oauth2.Config
	verifier   *oidc.IDTokenVerifier
	endSession string
}

// NewOIDC prepares OpenID Connect sign-in. It contacts nothing: Discover
// or Run reads the provider's discovery document.
func NewOIDC(o OIDCOptions) (*OIDC, error) {
	c := o.Config
	switch {
	case o.Store == nil || o.Users == nil || o.Sessions == nil:
		return nil, errors.New("identity: OpenID Connect needs the store and the session manager")
	case c.Issuer == "" || c.ClientID == "" || c.RedirectURL == "":
		return nil, errors.New("identity: OpenID Connect needs an issuer, a client ID and a redirect URL")
	}
	for _, role := range c.RoleMap {
		if roleRank(role) < 0 {
			return nil, fmt.Errorf("identity: OpenID Connect role map names unknown role %q", role)
		}
	}
	if !slices.Contains(o.Config.Scopes, oidc.ScopeOpenID) {
		o.Config.Scopes = append([]string{oidc.ScopeOpenID}, o.Config.Scopes...)
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: providerTimeout}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ClientLimit.Burst <= 0 || o.ClientLimit.Every <= 0 {
		o.ClientLimit = DefaultSignInClientLimit
	}
	if o.RetryMin <= 0 {
		o.RetryMin = time.Second
	}
	if o.RetryMax <= 0 {
		o.RetryMax = 5 * time.Minute
	}
	return &OIDC{o: o, limit: newLimiter(o.ClientLimit)}, nil
}

// Available reports whether discovery has succeeded, so a sign-in can
// start.
func (x *OIDC) Available() bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.ready != nil
}

func (x *OIDC) provider() *provider {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.ready
}

func (x *OIDC) clientContext(ctx context.Context) context.Context {
	ctx = oidc.ClientContext(ctx, x.o.HTTPClient)
	return context.WithValue(ctx, oauth2.HTTPClient, x.o.HTTPClient)
}

// Discover reads the provider's discovery document once. go-oidc checks
// that the document names the configured issuer. The key set is fetched
// when a token is first checked and again for a key ID it doesn't know,
// so the provider can rotate its keys.
func (x *OIDC) Discover(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	p, err := oidc.NewProvider(x.clientContext(ctx), x.o.Config.Issuer)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrOIDCUnavailable, err)
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := p.Claims(&meta); err != nil {
		return fmt.Errorf("%w: discovery document: %w", ErrOIDCUnavailable, err)
	}
	c := x.o.Config
	ready := &provider{
		oauth: oauth2.Config{
			ClientID: c.ClientID, ClientSecret: c.ClientSecret, Endpoint: p.Endpoint(),
			RedirectURL: c.RedirectURL, Scopes: c.Scopes,
		},
		verifier:   p.VerifierContext(x.clientContext(context.Background()), &oidc.Config{ClientID: c.ClientID, Now: x.o.Now}),
		endSession: meta.EndSession,
	}
	x.mu.Lock()
	x.ready = ready
	x.mu.Unlock()
	return nil
}

// Run reads the discovery document, retrying with a doubling wait while
// the provider can't be reached, then deletes expired sign-in state every
// ten minutes until ctx ends. A provider that is down never stops the
// server or local sign-in.
func (x *OIDC) Run(ctx context.Context) {
	wait := x.o.RetryMin
	for !x.Available() {
		err := x.Discover(ctx)
		if err == nil {
			x.o.Logger.Info("OpenID Connect provider ready", "issuer", x.o.Config.Issuer)
			break
		}
		x.o.Logger.Warn("OpenID Connect provider can't be reached; local sign-in still works",
			"issuer", x.o.Config.Issuer, "err", err, "retry_in", wait.String())
		if !sleepCtx(ctx, wait) {
			return
		}
		wait = min(wait*2, x.o.RetryMax)
	}
	for {
		if n, err := x.o.Store.Prune(ctx, x.o.Now()); err != nil {
			x.o.Logger.Warn("expired sign-in state could not be deleted", "err", err)
		} else if n > 0 {
			x.o.Logger.Debug("expired sign-in state deleted", "count", n)
		}
		if !sleepCtx(ctx, pruneEvery) {
			return
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// StartRequest is one sign-in to send to the provider.
type StartRequest struct {
	// Client is the caller's network, for rate limiting.
	Client string
	// Kind is store.OIDCClientWeb or store.OIDCClientMobile.
	Kind string
	// ReturnTo is the path a web sign-in returns to; "" means the base
	// path.
	ReturnTo string
	// AppChallenge, AppRedirect and AppState come from the mobile app.
	AppChallenge string
	AppRedirect  string
	AppState     string
	// LinkUserID links the provider account to this signed-in user
	// instead of signing in.
	LinkUserID string
}

// Started is where to send the browser, and the value for the flow
// cookie that ties the callback to this browser.
type Started struct {
	AuthURL string
	Binding string
}

// Start checks the request, keeps the sign-in for PendingTTL and returns
// the provider's authorization URL with state, nonce and an S256 PKCE
// challenge. It returns a *RateLimitError, a *FieldError,
// ErrOIDCUnavailable or a store error.
func (x *OIDC) Start(ctx context.Context, in StartRequest) (Started, error) {
	if wait := x.limit.take(in.Client, x.o.Now()); wait > 0 {
		return Started{}, &RateLimitError{RetryAfter: wait}
	}
	pending := store.OIDCPending{ClientKind: in.Kind, LinkUserID: in.LinkUserID}
	switch in.Kind {
	case store.OIDCClientWeb:
		ret, err := x.returnPath(in.ReturnTo)
		if err != nil {
			return Started{}, err
		}
		pending.ReturnTo = ret
	case store.OIDCClientMobile:
		if in.LinkUserID != "" {
			return Started{}, &FieldError{Field: "intent", Reason: "linking is for the web client"}
		}
		if !validChallenge(in.AppChallenge) {
			return Started{}, &FieldError{Field: "appChallenge", Reason: "want the base64url SHA-256 of the app's verifier"}
		}
		if !slices.Contains(x.o.Config.MobileRedirects, in.AppRedirect) {
			return Started{}, &FieldError{Field: "redirect", Reason: "not an allowed app redirect"}
		}
		if len(in.AppState) > 256 {
			return Started{}, &FieldError{Field: "appState", Reason: "at most 256 characters"}
		}
		pending.AppChallenge, pending.AppRedirect, pending.AppState = in.AppChallenge, in.AppRedirect, in.AppState
	default:
		return Started{}, &FieldError{Field: "client", Reason: "want web or mobile"}
	}
	p := x.provider()
	if p == nil {
		return Started{}, ErrOIDCUnavailable
	}
	state, binding, nonce := randomPassword(), randomPassword(), randomPassword()
	verifier := oauth2.GenerateVerifier()
	now := x.o.Now().UTC()
	pending.StateHash, pending.BindingHash = session.Hash(state), session.Hash(binding)
	pending.Nonce, pending.PKCEVerifier = nonce, verifier
	pending.CreatedAt, pending.ExpiresAt = now, now.Add(PendingTTL)
	if err := x.o.Store.CreatePending(ctx, pending); err != nil {
		return Started{}, err
	}
	authURL := p.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	return Started{AuthURL: authURL, Binding: binding}, nil
}

// returnPath checks a web return path: a path under the base path, with
// no scheme, host, backslash or control character. "" means the base
// path.
func (x *OIDC) returnPath(p string) (string, error) {
	base := x.o.Config.BasePath
	if p == "" {
		return base + "/", nil
	}
	bad := &FieldError{Field: "returnTo", Reason: "want a path under the dashboard's base path"}
	if len(p) > maxReturnTo || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\") {
		return "", bad
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", bad
		}
	}
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.User != nil {
		return "", bad
	}
	if base != "" && u.Path != base && !strings.HasPrefix(u.Path, base+"/") {
		return "", bad
	}
	if strings.Contains("/"+u.Path+"/", "/../") || strings.Contains("/"+u.Path+"/", "/./") {
		return "", bad
	}
	return p, nil
}

// validChallenge accepts an S256 challenge: 43 base64url characters.
func validChallenge(c string) bool {
	if len(c) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(c)
	return err == nil
}

// validVerifier accepts an RFC 7636 code verifier.
func validVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if !unreserved(v[i]) {
			return false
		}
	}
	return true
}

// unreserved reports whether c is an RFC 3986 unreserved character.
func unreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0
}

// s256 is the PKCE S256 challenge of a verifier.
func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Callback is the provider's redirect back.
type Callback struct {
	State, Code string
	// Error is the provider's error parameter, such as access_denied.
	Error string
	// Issuer is the iss parameter (RFC 9207), when the provider sends it.
	Issuer string
	// Binding is the flow cookie's value.
	Binding   string
	Client    string
	UserAgent string
}

// Finished is a callback's outcome. Redirect is where to send the
// browser, set whenever the state was found, refusals included. SignedIn
// is set for a web sign-in; a mobile sign-in redirects to the app with
// its code, and a link keeps the current session.
type Finished struct {
	Redirect string
	SignedIn *SignedIn
	Linked   bool
	// UserID is the user who signed in, on the web or for the app.
	UserID string
}

// Finish completes a sign-in. The state is taken once before anything
// else is checked, so it can never be replayed. It returns ErrOIDCState
// (with no Redirect), a *RateLimitError, or one of the sign-in errors
// with Redirect pointing back with the error's code.
func (x *OIDC) Finish(ctx context.Context, cb Callback) (Finished, error) {
	if wait := x.limit.take(cb.Client, x.o.Now()); wait > 0 {
		return Finished{}, &RateLimitError{RetryAfter: wait}
	}
	if cb.State == "" || len(cb.State) > 512 {
		return Finished{}, ErrOIDCState
	}
	pending, err := x.o.Store.TakePending(ctx, session.Hash(cb.State), x.o.Now())
	if errors.Is(err, store.ErrNotFound) {
		return Finished{}, ErrOIDCState
	}
	if err != nil {
		return Finished{}, err
	}
	out, err := x.finish(ctx, cb, pending)
	if err != nil {
		x.o.Logger.InfoContext(ctx, "OpenID Connect sign-in refused", "reason", OIDCErrorCode(err), "client", cb.Client)
		x.o.Audit.Failure(ctx, audit.Entry{Action: audit.OIDCLoginFailed, Actor: &audit.Actor{Kind: audit.ActorAnonymous},
			TargetID: pending.LinkUserID, Details: audit.Details{Reason: OIDCErrorCode(err), Client: clientKind(pending)}})
		return Finished{Redirect: failRedirect(pending, OIDCErrorCode(err))}, err
	}
	return out, nil
}

func (x *OIDC) finish(ctx context.Context, cb Callback, pending store.OIDCPending) (Finished, error) {
	if subtle.ConstantTimeCompare([]byte(session.Hash(cb.Binding)), []byte(pending.BindingHash)) != 1 {
		return Finished{}, fmt.Errorf("%w: the callback came to another browser", ErrOIDCFailed)
	}
	if cb.Error != "" {
		if cb.Error == "access_denied" {
			return Finished{}, ErrOIDCDenied
		}
		return Finished{}, fmt.Errorf("%w: provider error", ErrOIDCFailed)
	}
	p := x.provider()
	switch {
	case p == nil:
		return Finished{}, fmt.Errorf("%w: %w", ErrOIDCFailed, ErrOIDCUnavailable)
	case cb.Issuer != "" && cb.Issuer != x.o.Config.Issuer:
		return Finished{}, fmt.Errorf("%w: the callback names another issuer", ErrOIDCFailed)
	case cb.Code == "":
		return Finished{}, fmt.Errorf("%w: no code", ErrOIDCFailed)
	}
	claims, err := x.redeem(ctx, p, cb.Code, pending)
	if err != nil {
		return Finished{}, err
	}
	if pending.LinkUserID != "" {
		return x.link(ctx, pending, claims)
	}
	u, err := x.account(ctx, claims)
	if err != nil {
		return Finished{}, err
	}
	now := x.o.Now()
	if err := x.o.Store.RecordSignIn(ctx, claims.Issuer, claims.Subject, now); err != nil {
		return Finished{}, err
	}
	if pending.ClientKind == store.OIDCClientMobile {
		out, err := x.appRedirect(ctx, pending, u)
		out.UserID = u.ID
		return out, err
	}
	issue := audit.Attach(ctx, audit.Entry{Action: audit.OIDCLoginSucceeded, Actor: audit.User(u.ID), TargetID: u.ID,
		Details: audit.Details{Client: "web"}})
	secret, s, err := x.o.Sessions.Issue(issue, u.ID, session.Meta{IPPrefix: cb.Client, UserAgent: cb.UserAgent})
	if err != nil {
		return Finished{}, err
	}
	at := now.UTC().Truncate(time.Microsecond)
	u.LastSignInAt = &at
	x.o.Logger.InfoContext(ctx, "signed in with OpenID Connect", "user_id", u.ID, "session_id", s.ID, "client", cb.Client)
	return Finished{Redirect: pending.ReturnTo, SignedIn: &SignedIn{User: u, Session: s, Secret: secret}, UserID: u.ID}, nil
}

// idClaims are the ID token claims the server reads.
type idClaims struct {
	Issuer, Subject   string
	Email             string
	PreferredUsername string
	Name              string
	Groups            []string
}

// redeem exchanges the code with the PKCE verifier and checks the ID
// token: signature, issuer, audience and expiry (go-oidc), and the nonce,
// which go-oidc leaves to the caller.
func (x *OIDC) redeem(ctx context.Context, p *provider, code string, pending store.OIDCPending) (idClaims, error) {
	cctx, cancel := context.WithTimeout(x.clientContext(ctx), providerTimeout)
	defer cancel()
	tok, err := p.oauth.Exchange(cctx, code, oauth2.VerifierOption(pending.PKCEVerifier))
	if err != nil {
		// The error can quote the provider's answer; only its kind is
		// logged.
		var re *oauth2.RetrieveError
		reason := "no answer"
		if errors.As(err, &re) {
			reason = re.ErrorCode
		}
		x.o.Logger.WarnContext(ctx, "OpenID Connect code exchange failed", "reason", reason)
		return idClaims{}, fmt.Errorf("%w: code exchange", ErrOIDCFailed)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return idClaims{}, fmt.Errorf("%w: no ID token", ErrOIDCFailed)
	}
	idt, err := p.verifier.Verify(cctx, raw)
	if err != nil {
		x.o.Logger.WarnContext(ctx, "OpenID Connect ID token refused", "err", err)
		return idClaims{}, fmt.Errorf("%w: ID token", ErrOIDCFailed)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(pending.Nonce)) != 1 {
		return idClaims{}, fmt.Errorf("%w: nonce mismatch", ErrOIDCFailed)
	}
	var all map[string]any
	if err := idt.Claims(&all); err != nil {
		return idClaims{}, fmt.Errorf("%w: ID token claims", ErrOIDCFailed)
	}
	c := idClaims{Issuer: idt.Issuer, Subject: idt.Subject}
	c.Email, _ = all["email"].(string)
	c.PreferredUsername, _ = all["preferred_username"].(string)
	c.Name, _ = all["name"].(string)
	if x.o.Config.GroupsClaim != "" {
		c.Groups = stringList(all[x.o.Config.GroupsClaim])
	}
	return c, nil
}

// stringList reads a claim that is a list of strings or one string.
func stringList(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// roleRank orders roles by privilege; -1 for an unknown role.
func roleRank(role string) int {
	return slices.Index([]string{store.RoleViewer, store.RoleOperator, store.RoleAdmin}, role)
}

// mappedRole is the role the groups give: the highest mapped one, viewer
// when none maps, and "" when no map is configured.
func (x *OIDC) mappedRole(groups []string) string {
	if len(x.o.Config.RoleMap) == 0 {
		return ""
	}
	role := store.RoleViewer
	for _, g := range groups {
		if r, ok := x.o.Config.RoleMap[g]; ok && roleRank(r) > roleRank(role) {
			role = r
		}
	}
	return role
}

// account finds the user bound to the provider account, or creates one
// when automatic accounts are on. With a role map, the role follows the
// groups of this sign-in.
func (x *OIDC) account(ctx context.Context, c idClaims) (store.User, error) {
	_, u, err := x.o.Store.Identity(ctx, c.Issuer, c.Subject)
	switch {
	case errors.Is(err, store.ErrNotFound):
		if !x.o.Config.AutoCreate {
			return store.User{}, ErrOIDCNotLinked
		}
		return x.create(ctx, c)
	case err != nil:
		return store.User{}, err
	case u.Disabled:
		return store.User{}, fmt.Errorf("%w: the user is disabled", ErrOIDCFailed)
	}
	if role := x.mappedRole(c.Groups); role != "" && role != u.Role {
		change := audit.Attach(ctx, audit.Entry{Action: audit.UserRoleChanged, Actor: audit.User(u.ID), TargetID: u.ID,
			Details: audit.Details{Role: role, OldRole: u.Role, Method: "oidc"}})
		updated, err := x.o.Users.Update(change, u.ID, store.UserPatch{Role: &role})
		if errors.Is(err, store.ErrConflict) {
			// The groups would demote the last enabled administrator.
			x.o.Logger.WarnContext(ctx, "OpenID Connect groups would remove the last administrator; sign-in refused", "user_id", u.ID)
			return store.User{}, fmt.Errorf("%w: last administrator", ErrOIDCFailed)
		}
		if err != nil {
			return store.User{}, err
		}
		x.o.Logger.InfoContext(ctx, "role changed by OpenID Connect groups", "user_id", u.ID, "role", role)
		u = updated
	}
	return u, nil
}

// create adds a user for a provider account. Its username comes from the
// preferred username or the email's local part; a taken name gets a
// random suffix, so an existing account is never taken over.
func (x *OIDC) create(ctx context.Context, c idClaims) (store.User, error) {
	role := x.mappedRole(c.Groups)
	if role == "" {
		role = store.RoleViewer
	}
	var display *string
	if name := strings.TrimSpace(c.Name); name != "" && utf8.RuneCountInString(name) <= 128 {
		display = &name
	}
	base := usernameFrom(c)
	for attempt := range 4 {
		name := base
		if attempt > 0 {
			name = cutRunes(base, MaxUsernameLen-9) + "-" + randomPassword()[:8]
		}
		created := audit.Attach(ctx, audit.Entry{Action: audit.UserCreated, Actor: &audit.Actor{Kind: audit.ActorAnonymous},
			Details: audit.Details{Role: role, Method: "oidc"}})
		u, err := x.o.Store.CreateUserWithIdentity(created, store.NewUser{Username: name, DisplayName: display, Role: role,
			PasswordHash: noLocalPassword}, c.Issuer, c.Subject)
		if errors.Is(err, store.ErrConflict) {
			// A taken username, or a concurrent sign-in that bound the
			// same account first.
			if _, bound, err := x.o.Store.Identity(ctx, c.Issuer, c.Subject); err == nil {
				return bound, nil
			}
			continue
		}
		if err != nil {
			return store.User{}, err
		}
		x.o.Logger.InfoContext(ctx, "user created by OpenID Connect sign-in", "user_id", u.ID, "role", u.Role)
		return u, nil
	}
	return store.User{}, fmt.Errorf("%w: no free username", ErrOIDCFailed)
}

// clientKind names the client a sign-in was for, for the audit log.
func clientKind(p store.OIDCPending) string {
	if p.ClientKind == store.OIDCClientMobile {
		return "mobile"
	}
	return "web"
}

// usernameFrom picks a username for a new user.
func usernameFrom(c idClaims) string {
	for _, v := range []string{c.PreferredUsername, strings.SplitN(c.Email, "@", 2)[0]} {
		v = strings.TrimSpace(v)
		if v != "" && utf8.ValidString(v) && !strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return cutRunes(v, MaxUsernameLen)
		}
	}
	return "oidc-" + session.Hash(c.Issuer + "\x00" + c.Subject)[:12]
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// link binds the provider account to the signed-in user that started the
// link.
func (x *OIDC) link(ctx context.Context, pending store.OIDCPending, c idClaims) (Finished, error) {
	_, bound, err := x.o.Store.Identity(ctx, c.Issuer, c.Subject)
	switch {
	case err == nil && bound.ID == pending.LinkUserID:
		return Finished{Redirect: pending.ReturnTo, Linked: true}, nil
	case err == nil:
		return Finished{}, ErrOIDCLinkConflict
	case !errors.Is(err, store.ErrNotFound):
		return Finished{}, err
	}
	link := audit.Attach(ctx, audit.Entry{Action: audit.OIDCLinked, Actor: audit.User(pending.LinkUserID), TargetID: pending.LinkUserID})
	if _, err := x.o.Store.Link(link, pending.LinkUserID, c.Issuer, c.Subject); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return Finished{}, ErrOIDCLinkConflict
		}
		if errors.Is(err, store.ErrNotFound) {
			return Finished{}, fmt.Errorf("%w: the user is gone", ErrOIDCFailed)
		}
		return Finished{}, err
	}
	x.o.Logger.InfoContext(ctx, "OpenID Connect account linked", "user_id", pending.LinkUserID)
	return Finished{Redirect: pending.ReturnTo, Linked: true}, nil
}

// appRedirect hands the app a single-use code bound to its challenge.
func (x *OIDC) appRedirect(ctx context.Context, pending store.OIDCPending, u store.User) (Finished, error) {
	code := randomCode()
	now := x.o.Now().UTC()
	if err := x.o.Store.CreateAppCode(ctx, store.OIDCAppCode{CodeHash: session.Hash(code), UserID: u.ID,
		AppChallenge: pending.AppChallenge, CreatedAt: now, ExpiresAt: now.Add(AppCodeTTL)}); err != nil {
		return Finished{}, err
	}
	x.o.Logger.InfoContext(ctx, "OpenID Connect sign-in handed to the app", "user_id", u.ID)
	return Finished{Redirect: withQuery(pending.AppRedirect, "app_code", code, "app_state", pending.AppState)}, nil
}

// randomCode is 32 random bytes in 43 base64url characters.
func randomCode() string {
	return session.NewSecret()
}

// failRedirect sends a refused sign-in back where it came from, with the
// error's code.
func failRedirect(p store.OIDCPending, code string) string {
	if p.ClientKind == store.OIDCClientMobile {
		return withQuery(p.AppRedirect, "error", code, "app_state", p.AppState)
	}
	return withQuery(p.ReturnTo, "oidc_error", code)
}

// withQuery adds the non-empty pairs to the URL's query.
func withQuery(raw string, pairs ...string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// AppExchange is the mobile app's request for a device session.
type AppExchange struct {
	Code, Verifier, DeviceName string
	Client, UserAgent          string
}

// Exchange turns a mobile app code into a device session. The code is
// taken before the verifier is checked, so a wrong verifier burns it. It
// returns a *RateLimitError, a *FieldError, ErrAppCode or a store error.
func (x *OIDC) Exchange(ctx context.Context, in AppExchange) (SignedIn, error) {
	if wait := x.limit.take(in.Client, x.o.Now()); wait > 0 {
		return SignedIn{}, &RateLimitError{RetryAfter: wait}
	}
	name := strings.TrimSpace(in.DeviceName)
	switch {
	case !validChallenge(in.Code):
		return SignedIn{}, &FieldError{Field: "appCode", Reason: "want 43 base64url characters"}
	case !validVerifier(in.Verifier):
		return SignedIn{}, &FieldError{Field: "appVerifier", Reason: "want an RFC 7636 code verifier"}
	case name == "" || utf8.RuneCountInString(name) > 128 || !utf8.ValidString(name):
		return SignedIn{}, &FieldError{Field: "deviceName", Reason: "want 1 to 128 characters"}
	}
	c, err := x.o.Store.TakeAppCode(ctx, session.Hash(in.Code), x.o.Now())
	if errors.Is(err, store.ErrNotFound) {
		return SignedIn{}, ErrAppCode
	}
	if err != nil {
		return SignedIn{}, err
	}
	if subtle.ConstantTimeCompare([]byte(s256(in.Verifier)), []byte(c.AppChallenge)) != 1 {
		x.o.Logger.InfoContext(ctx, "app code refused: verifier does not match", "client", in.Client)
		return SignedIn{}, ErrAppCode
	}
	u, err := x.o.Users.Get(ctx, c.UserID)
	if errors.Is(err, store.ErrNotFound) || err == nil && u.Disabled {
		return SignedIn{}, ErrAppCode
	}
	if err != nil {
		return SignedIn{}, err
	}
	issue := audit.Attach(ctx, audit.Entry{Action: audit.OIDCLoginSucceeded, Actor: audit.User(u.ID), TargetID: u.ID,
		Details: audit.Details{Client: "mobile"}})
	secret, s, err := x.o.Sessions.Issue(issue, u.ID, session.Meta{IPPrefix: in.Client, UserAgent: in.UserAgent,
		Kind: store.SessionDevice, DeviceLabel: name})
	if err != nil {
		return SignedIn{}, err
	}
	x.o.Logger.InfoContext(ctx, "device signed in with OpenID Connect", "user_id", u.ID, "session_id", s.ID, "client", in.Client)
	return SignedIn{User: u, Session: s, Secret: secret}, nil
}

// SignOutURL is where to send the browser to end the provider's session
// too: the end-session endpoint with client_id and the post-logout
// redirect. It is "" when the provider has no such endpoint or the user
// has no account at it. No ID token is kept for id_token_hint.
func (x *OIDC) SignOutURL(ctx context.Context, userID string) (string, error) {
	p := x.provider()
	if p == nil || p.endSession == "" {
		return "", nil
	}
	ids, err := x.o.Store.Identities(ctx, userID)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(ids, func(i store.OIDCIdentity) bool { return i.Issuer == x.o.Config.Issuer }) {
		return "", nil
	}
	return withQuery(p.endSession, "client_id", x.o.Config.ClientID, "post_logout_redirect_uri", x.o.Config.PostLogoutURL), nil
}

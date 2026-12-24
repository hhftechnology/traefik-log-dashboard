// Package audit records the append-only history of sensitive account,
// credential and permission changes: who did what, to what, when and with
// what outcome. It never records a secret. Every action has a fixed
// target kind and a fixed list of detail fields it may carry; anything
// else is refused, so a password, token or request body can't reach the
// log by accident.
//
// A change is recorded in the same store transaction as the write it
// describes: Attach puts its entry in the context of that write, and the
// write fails when the entry can't be stored (fail closed). Events that
// describe no write, such as a refused sign-in, are recorded on their
// own through a Recorder, which bounds how many it writes.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Action names one kind of audited change.
type Action string

// The actions, a closed set. Later packets add their own (agents in
// T11.2, alert rules and destinations in T13).
const (
	SetupCompleted           Action = "setup.completed"
	LoginSucceeded           Action = "auth.login.succeeded"
	LoginFailed              Action = "auth.login.failed"
	Logout                   Action = "auth.logout"
	PasswordChanged          Action = "auth.password_changed"
	TOTPEnrolled             Action = "auth.totp.enrolled"
	TOTPDisabled             Action = "auth.totp.disabled"
	TOTPReset                Action = "auth.totp.reset"
	RecoveryCodeUsed         Action = "auth.recovery_code.used"
	RecoveryCodesRegenerated Action = "auth.recovery_codes.regenerated"
	OIDCLoginSucceeded       Action = "auth.oidc.login.succeeded"
	OIDCLoginFailed          Action = "auth.oidc.login.failed"
	OIDCLinked               Action = "auth.oidc.linked"
	SessionRevoked           Action = "session.revoked"
	TokenCreated             Action = "token.created"
	TokenRevoked             Action = "token.revoked"
	UserCreated              Action = "user.created"
	UserDisabled             Action = "user.disabled"
	UserEnabled              Action = "user.enabled"
	UserDeleted              Action = "user.deleted"
	UserRoleChanged          Action = "user.role_changed"
	UserPasswordReset        Action = "user.password_reset"
	GrantAdded               Action = "grant.added"
	GrantRemoved             Action = "grant.removed"
	SettingsChanged          Action = "settings.changed"
	// The raw archive's audited actions (T12.4): an export, a change of
	// its settings and a purge of its records.
	ArchiveExported        Action = "archive.export"
	ArchiveSettingsChanged Action = "archive.settings.update"
	ArchivePurged          Action = "archive.purge"
	// Agent management's audited actions (T11.2): a registered agent
	// created, changed or deleted, and an import or export of the list.
	AgentCreated   Action = "agent.created"
	AgentUpdated   Action = "agent.updated"
	AgentDeleted   Action = "agent.deleted"
	AgentsImported Action = "agent.imported"
	AgentsExported Action = "agent.exported"
)

// Target kinds.
const (
	TargetUser     = "user"
	TargetSession  = "session"
	TargetToken    = "token"
	TargetSettings = "settings"
	TargetAgent    = "agent"
)

// Actor kinds.
const (
	// ActorUser is a signed-in user, or the user signing in.
	ActorUser = "user"
	// ActorAPIToken is a user acting through one of its API tokens.
	ActorAPIToken = "api_token"
	// ActorSetup is whoever held the one-time setup token.
	ActorSetup = "setup_token"
	// ActorAnonymous is a caller the server does not know, such as a
	// refused sign-in.
	ActorAnonymous = "anonymous"
)

// Outcomes.
const (
	Success = store.AuditSuccess
	Failure = store.AuditFailure
)

// spec is what an action may record.
type spec struct {
	target  string   // the target kind
	fields  []string // the detail fields it may carry
	failure bool     // it records a refusal, not a change
}

var catalog = map[Action]spec{
	SetupCompleted:           {target: TargetUser},
	LoginSucceeded:           {target: TargetUser, fields: []string{"method"}},
	LoginFailed:              {target: TargetUser, fields: []string{"reason", "suppressed"}, failure: true},
	Logout:                   {target: TargetSession},
	PasswordChanged:          {target: TargetUser},
	TOTPEnrolled:             {target: TargetUser},
	TOTPDisabled:             {target: TargetUser},
	TOTPReset:                {target: TargetUser},
	RecoveryCodeUsed:         {target: TargetUser},
	RecoveryCodesRegenerated: {target: TargetUser},
	OIDCLoginSucceeded:       {target: TargetUser, fields: []string{"client"}},
	OIDCLoginFailed:          {target: TargetUser, fields: []string{"reason", "client", "suppressed"}, failure: true},
	OIDCLinked:               {target: TargetUser},
	SessionRevoked:           {target: TargetSession, fields: []string{"user_id", "scope"}},
	TokenCreated:             {target: TargetToken, fields: []string{"scopes", "agent_ids", "expires_in_days"}},
	TokenRevoked:             {target: TargetToken},
	UserCreated:              {target: TargetUser, fields: []string{"role", "method"}},
	UserDisabled:             {target: TargetUser},
	UserEnabled:              {target: TargetUser},
	UserDeleted:              {target: TargetUser},
	UserRoleChanged:          {target: TargetUser, fields: []string{"role", "old_role", "method"}},
	UserPasswordReset:        {target: TargetUser},
	GrantAdded:               {target: TargetUser, fields: []string{"permissions", "agent_ids", "all_agents"}},
	GrantRemoved:             {target: TargetUser, fields: []string{"permissions", "agent_ids", "all_agents"}},
	SettingsChanged:          {target: TargetSettings, fields: []string{"fields"}},
	ArchiveExported:          {target: TargetAgent, fields: []string{"format", "records", "truncated", "filters", "query_strings"}},
	ArchiveSettingsChanged:   {target: TargetSettings, fields: []string{"fields"}},
	ArchivePurged:            {target: TargetSettings},
	AgentCreated:             {target: TargetAgent, fields: []string{"token_set", "disabled"}},
	AgentUpdated:             {target: TargetAgent, fields: []string{"fields", "bulk"}},
	AgentDeleted:             {target: TargetAgent, fields: []string{"bulk"}},
	AgentsImported:           {target: TargetSettings, fields: []string{"format", "created", "updated", "skipped", "on_conflict"}},
	AgentsExported:           {target: TargetSettings, fields: []string{"records"}},
}

// Actions returns every action, sorted.
func Actions() []Action {
	out := make([]Action, 0, len(catalog))
	for a := range catalog {
		out = append(out, a)
	}
	slices.Sort(out)
	return out
}

// Known reports whether a is an action of the catalog.
func Known(a Action) bool {
	_, ok := catalog[a]
	return ok
}

// TargetKind returns the kind of target an action records.
func TargetKind(a Action) string { return catalog[a].target }

// Details are the typed fields an entry may carry. Each action accepts
// only the fields its catalog entry lists: never a password, a token, a
// code, a header or a request body.
type Details struct {
	// Role is the role a user was given; OldRole the one it had.
	Role    string `json:"role,omitempty"`
	OldRole string `json:"old_role,omitempty"`
	// Method is how a sign-in or change happened: password, totp,
	// recovery_code or oidc.
	Method string `json:"method,omitempty"`
	// Reason says why a sign-in was refused, as one of a few codes.
	Reason string `json:"reason,omitempty"`
	// Client is the kind of client: web or mobile.
	Client string `json:"client,omitempty"`
	// Scope says which sessions a revocation ended: one, others or all.
	Scope string `json:"scope,omitempty"`
	// UserID is the user whose session an administrator ended.
	UserID string `json:"user_id,omitempty"`
	// Permissions are permissions granted or removed.
	Permissions []string `json:"permissions,omitempty"`
	// Scopes are an API token's permissions.
	Scopes []string `json:"scopes,omitempty"`
	// AgentIDs are agents granted, removed or a token is limited to.
	AgentIDs []string `json:"agent_ids,omitempty"`
	// AllAgents is set when access to every agent was granted or removed.
	AllAgents bool `json:"all_agents,omitempty"`
	// ExpiresInDays is an API token's lifetime.
	ExpiresInDays int `json:"expires_in_days,omitempty"`
	// Fields are the names of the settings a change set.
	Fields []string `json:"fields,omitempty"`
	// Suppressed counts refusals left out since the last one recorded,
	// because they came too fast.
	Suppressed int `json:"suppressed,omitempty"`
	// Format, Records, Truncated, Filters and QueryStrings describe an
	// archive export: csv or ndjson, how many records it held, whether
	// it stopped at the cap, the names of the filters used and whether
	// it held query strings. Never the records themselves.
	Format       string   `json:"format,omitempty"`
	Records      int      `json:"records,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
	Filters      []string `json:"filters,omitempty"`
	QueryStrings bool     `json:"query_strings,omitempty"`
	// TokenSet and Disabled describe a new agent: whether it was given a
	// token (never the token) and whether it starts disabled. Bulk marks
	// a change made by a bulk call.
	TokenSet bool `json:"token_set,omitempty"`
	Disabled bool `json:"disabled,omitempty"`
	Bulk     bool `json:"bulk,omitempty"`
	// Created, Updated and Skipped count an agent import's entries, and
	// OnConflict says what it did with an address already registered:
	// skip or replace.
	Created    int    `json:"created,omitempty"`
	Updated    int    `json:"updated,omitempty"`
	Skipped    int    `json:"skipped,omitempty"`
	OnConflict string `json:"on_conflict,omitempty"`
}

// Closed values of the detail fields that are words, not identifiers.
var (
	methods = []string{"password", "totp", "recovery_code", "oidc"}
	reasons = []string{"credentials", "second_factor",
		"access_denied", "not_linked", "link_conflict", "sign_in_failed"}
	clients   = []string{"web", "mobile"}
	scopes    = []string{"one", "others", "all"}
	roles     = []string{store.RoleViewer, store.RoleOperator, store.RoleAdmin}
	formats   = []string{"csv", "ndjson", "v4", "v3-browser"}
	conflicts = []string{"skip", "replace"}
)

var (
	idPattern         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	permissionPattern = regexp.MustCompile(`^[a-z][a-z-]*:[a-z][a-z-]*$`)
	fieldPattern      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
)

// ErrInvalid means an entry breaks the catalog: an unknown action, a
// detail field the action does not take, or a value outside its set.
var ErrInvalid = fmt.Errorf("%w: audit entry", store.ErrInvalid)

// check reports a detail value outside what its field accepts.
func (d Details) check() error {
	oneOf := func(name, v string, set []string) error {
		if v != "" && !slices.Contains(set, v) {
			return fmt.Errorf("%w: %s %q", ErrInvalid, name, v)
		}
		return nil
	}
	all := func(name string, vs []string, re *regexp.Regexp) error {
		if len(vs) > store.MaxAccessAgents {
			return fmt.Errorf("%w: %s has %d values", ErrInvalid, name, len(vs))
		}
		for _, v := range vs {
			if !re.MatchString(v) {
				return fmt.Errorf("%w: %s value %q", ErrInvalid, name, v)
			}
		}
		return nil
	}
	return errors.Join(
		oneOf("role", d.Role, roles), oneOf("old_role", d.OldRole, roles), oneOf("method", d.Method, methods),
		oneOf("reason", d.Reason, reasons), oneOf("client", d.Client, clients), oneOf("scope", d.Scope, scopes),
		oneOf("format", d.Format, formats), oneOf("on_conflict", d.OnConflict, conflicts),
		all("filters", d.Filters, fieldPattern),
		all("user_id", nonEmpty(d.UserID), idPattern), all("permissions", d.Permissions, permissionPattern),
		all("scopes", d.Scopes, permissionPattern), all("agent_ids", d.AgentIDs, idPattern),
		all("fields", d.Fields, fieldPattern),
	)
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// encode returns d as a JSON object holding only the fields allowed.
func (d Details) encode(allowed []string) ([]byte, error) {
	if err := d.check(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	for k := range keys {
		if !slices.Contains(allowed, k) {
			return nil, fmt.Errorf("%w: detail %q is not one this action records", ErrInvalid, k)
		}
	}
	return b, nil
}

// Actor is who acted.
type Actor struct {
	Kind string
	ID   string
}

// Entry is one change to record. TargetID may be empty when the write
// creates the target: the store then fills in the new record's ID.
type Entry struct {
	Action   Action
	Outcome  string // empty means Success
	Actor    *Actor // nil means the actor of the context
	TargetID string
	Details  Details
}

type requestKey struct{}

type requestInfo struct{ id, ipPrefix string }

// WithRequest returns ctx carrying the request's ID and the caller's
// network (such as 192.0.2.0/24), which every entry recorded with it
// keeps. Never the full address.
func WithRequest(ctx context.Context, requestID, ipPrefix string) context.Context {
	return context.WithValue(ctx, requestKey{}, requestInfo{id: requestID, ipPrefix: ipPrefix})
}

type actorKey struct{}

// WithActor returns ctx whose entries name a as the actor, for callers
// that are not signed in yet, such as a user signing in.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// User is the actor for a user acting for itself before it is signed in.
func User(id string) *Actor { return &Actor{Kind: ActorUser, ID: id} }

// actorFrom returns the entry's actor, the one WithActor set, or the
// signed-in caller.
func actorFrom(ctx context.Context, e Entry) Actor {
	if e.Actor != nil {
		return *e.Actor
	}
	if a, ok := ctx.Value(actorKey{}).(Actor); ok {
		return a
	}
	if p, ok := auth.FromContext(ctx); ok && p.ID != "" {
		if p.TokenID != "" {
			return Actor{Kind: ActorAPIToken, ID: p.ID}
		}
		return Actor{Kind: ActorUser, ID: p.ID}
	}
	return Actor{Kind: ActorAnonymous}
}

// Event builds the stored form of e, with the actor and request of ctx.
// It returns an error wrapping ErrInvalid when e breaks the catalog.
func Event(ctx context.Context, e Entry) (store.AuditEvent, error) {
	sp, ok := catalog[e.Action]
	if !ok {
		return store.AuditEvent{}, fmt.Errorf("%w: unknown action %q", ErrInvalid, e.Action)
	}
	outcome := e.Outcome
	if outcome == "" {
		outcome = Success
	}
	if outcome != Success && outcome != Failure || outcome == Failure && !sp.failure {
		return store.AuditEvent{}, fmt.Errorf("%w: outcome %q for %s", ErrInvalid, outcome, e.Action)
	}
	details, err := e.Details.encode(sp.fields)
	if err != nil {
		return store.AuditEvent{}, fmt.Errorf("%s: %w", e.Action, err)
	}
	actor := actorFrom(ctx, e)
	req, _ := ctx.Value(requestKey{}).(requestInfo)
	return store.AuditEvent{
		ActorKind: actor.Kind, ActorID: actor.ID, Action: string(e.Action),
		TargetKind: sp.target, TargetID: e.TargetID, Outcome: outcome,
		RequestID: req.id, IPPrefix: req.ipPrefix, Details: details,
	}, nil
}

// Attach returns ctx carrying entries for the one store write it is
// passed to: they are stored in that write's transaction, and the write
// fails when they can't be. An entry that breaks the catalog fails the
// write too.
func Attach(ctx context.Context, entries ...Entry) context.Context {
	events := make([]store.AuditEvent, 0, len(entries))
	for _, e := range entries {
		ev, err := Event(ctx, e)
		if err != nil {
			return store.WithAuditError(ctx, err)
		}
		events = append(events, ev)
	}
	return store.WithAudit(ctx, events...)
}

// DefaultFailureLimit bounds recorded refusals: 20 at once, then one
// every 6 seconds (at most 14,400 a day). Refusals beyond it are counted
// in the next one recorded.
var DefaultFailureLimit = FailureLimit{Burst: 20, Every: 6 * time.Second}

// FailureLimit bounds how many refusals a Recorder writes.
type FailureLimit struct {
	Burst int
	Every time.Duration
}

// Recorder writes entries that describe no store write. A nil Recorder
// records nothing.
type Recorder struct {
	store store.Audit
	log   *slog.Logger
	now   func() time.Time
	limit FailureLimit

	mu         sync.Mutex
	tokens     float64
	last       time.Time
	suppressed int
}

// RecorderOptions are what NewRecorder needs. Zero values mean the
// defaults.
type RecorderOptions struct {
	Logger *slog.Logger
	Now    func() time.Time
	Limit  FailureLimit
}

// NewRecorder returns a recorder over a.
func NewRecorder(a store.Audit, o RecorderOptions) *Recorder {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Limit.Burst <= 0 || o.Limit.Every <= 0 {
		o.Limit = DefaultFailureLimit
	}
	return &Recorder{store: a, log: o.Logger, now: o.Now, limit: o.Limit, tokens: float64(o.Limit.Burst)}
}

// Record writes one entry in its own transaction, for a change made
// outside the store's transactions, such as an archive purge. It returns
// the error when the entry can't be written.
func (r *Recorder) Record(ctx context.Context, e Entry) error {
	if r == nil {
		return nil
	}
	ev, err := Event(ctx, e)
	if err != nil {
		return err
	}
	_, err = r.store.Append(context.WithoutCancel(ctx), ev)
	return err
}

// Failure records a refusal, such as a failed sign-in, in its own
// transaction. Refusals that come faster than the limit are counted, not
// written, so a flood of them can't fill the disk; the next one written
// carries the count. A failure to write is logged, never returned: the
// refusal stands either way.
func (r *Recorder) Failure(ctx context.Context, e Entry) {
	if r == nil {
		return
	}
	e.Outcome = Failure
	n, ok := r.allow()
	if !ok {
		return
	}
	e.Details.Suppressed = n
	ev, err := Event(ctx, e)
	if err == nil {
		_, err = r.store.Append(context.WithoutCancel(ctx), ev)
	}
	if err != nil {
		r.log.WarnContext(ctx, "audit entry could not be written", "action", string(e.Action), "err", err)
	}
}

// allow takes one refusal from the bucket and returns how many were
// suppressed before it, or counts it as suppressed.
func (r *Recorder) allow() (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if !r.last.IsZero() {
		r.tokens = min(float64(r.limit.Burst), r.tokens+float64(now.Sub(r.last))/float64(r.limit.Every))
	}
	r.last = now
	if r.tokens < 1 {
		r.suppressed++
		return 0, false
	}
	r.tokens--
	n := r.suppressed
	r.suppressed = 0
	return n, true
}

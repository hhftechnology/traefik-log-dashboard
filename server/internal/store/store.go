// Package store is the dashboard's one repository contract. Every engine
// (SQLite by default, PostgreSQL when configured) implements these
// interfaces and passes the same suite in storetest, so the rest of the
// server never depends on which engine holds its state.
//
// All times are UTC and kept to the microsecond. Methods return the typed
// errors below, wrapped with detail; test them with errors.Is.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Typed errors shared by every engine.
var (
	// ErrNotFound means the record, or one it refers to, does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrConflict means the write clashes with an existing record.
	ErrConflict = errors.New("store: conflict")
	// ErrInvalid means an input value is outside what the contract accepts.
	ErrInvalid = errors.New("store: invalid input")
	// ErrImmutable means the record may not be changed this way, such as
	// editing or deleting an agent defined in the environment.
	ErrImmutable = errors.New("store: immutable")
	// ErrIdentityMismatch means the database belongs to another install
	// than the state directory's marker. It is never overwritten.
	ErrIdentityMismatch = errors.New("store: database identity does not match this install")
	// ErrSchemaTooNew means the database was migrated by a newer release.
	ErrSchemaTooNew = errors.New("store: database schema is newer than this release")
	// ErrUnavailable means the database cannot be used. There is no
	// fallback to another store.
	ErrUnavailable = errors.New("store: unavailable")
)

// Causes of ErrUnavailable that the readiness report names, so an operator
// can tell a full disk from a damaged file (T21.4). Each is also
// ErrUnavailable.
var (
	ErrDiskFull = fmt.Errorf("%w: the disk or volume holding the database is full", ErrUnavailable)
	ErrDamaged  = fmt.Errorf("%w: the database file is damaged; restore it from a backup", ErrUnavailable)
	ErrReadOnly = fmt.Errorf("%w: the database can't be written", ErrUnavailable)
	// ErrOtherEngine: the state directory's data is in the other engine.
	ErrOtherEngine = fmt.Errorf("%w: this state directory belongs to the other database engine, and data is not moved between engines; "+
		"set DASHBOARD_STORE back, or use a new state directory", ErrUnavailable)
)

// PublicMessage names the typed error in err without its detail, which can
// hold host paths, for the readiness report callers see.
func PublicMessage(err error) string {
	for _, e := range []error{ErrIdentityMismatch, ErrSchemaTooNew, ErrDiskFull, ErrDamaged, ErrReadOnly, ErrOtherEngine, ErrUnavailable, ErrNotFound,
		ErrConflict, ErrInvalid, ErrImmutable} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return "store: not ready"
}

// Store is an open state store. Close it on shutdown.
type Store interface {
	Agents() Agents
	Selection() Selection
	Destinations() Destinations
	AlertRules() AlertRules
	DeliveryHistory() DeliveryHistory
	ThresholdState() ThresholdState
	Snapshots() Snapshots
	// AlertStates, AlertRuns and SchedulerLease are the alert scheduler's
	// state (T13.1).
	AlertStates() AlertStates
	AlertRuns() AlertRuns
	SchedulerLease() SchedulerLease
	// Outbox holds alert notifications until they are delivered (T13.2).
	Outbox() Outbox
	// AlertHistory reads and prunes triggered alerts with their
	// deliveries (T13.4).
	AlertHistory() AlertHistory
	Settings() Settings
	Setup() Setup
	Users() Users
	Sessions() Sessions
	APITokens() APITokens
	SecondFactors() SecondFactors
	Access() Access
	OIDC() OIDC
	Ingest() Ingest
	Summaries() Summaries
	// GeoSummaries holds the geography breakdown (T27.3): the same layout
	// as Summaries, in tables of its own.
	GeoSummaries() Summaries
	// Archive is the opt-in raw archive (T12.4).
	Archive() Archive
	// Audit is the append-only audit log.
	Audit() Audit
	// Engine names the engine, such as "sqlite".
	Engine() string
	// Ping reports whether the store can serve requests.
	Ping(ctx context.Context) error
	Close() error
}

// AgentSource says who manages an agent.
type AgentSource string

const (
	// SourceUser agents are added and edited through the API.
	SourceUser AgentSource = "user"
	// SourceEnv agents come from the environment; only their status and
	// last-seen time change at run time.
	SourceEnv AgentSource = "env"
)

// Agent is a registered agent. Its token is never part of it; read it
// with Agents.Credential.
type Agent struct {
	ID            string
	Name          string
	URL           string
	ConfiguredURL string
	Source        AgentSource
	Location      string // "on-site" or "off-site"
	Number        int64
	Status        string
	Description   string
	Tags          []string
	LastSeen      *time.Time
	HasToken      bool
	// Enabled is false for an agent a user disabled; environment agents
	// are always enabled.
	Enabled bool
	// CreatedAt is when the agent was registered, UpdatedAt when its
	// registration last changed. Health results (Status, LastSeen) don't
	// change UpdatedAt.
	CreatedAt time.Time
	UpdatedAt time.Time
}

// NewAgent is the input to Agents.Create. ID may be empty: the store then
// assigns "agent-NNN" from the next number.
type NewAgent struct {
	ID            string
	Name          string
	URL           string
	ConfiguredURL string
	Token         string
	Source        AgentSource // empty means SourceUser
	Location      string      // empty means "on-site"
	Description   string
	Tags          []string
	// Disabled registers the agent disabled.
	Disabled bool
	// UniqueURL refuses the agent with ErrConflict when another agent has
	// the same URL (SameAgentURL), in the same transaction as the insert.
	UniqueURL bool
}

// AgentPatch changes the fields that are not nil. Environment agents
// accept only Status and LastSeen.
type AgentPatch struct {
	Name          *string
	URL           *string
	ConfiguredURL *string
	Token         *string
	Location      *string
	Status        *string
	Description   *string
	Tags          *[]string
	LastSeen      *time.Time
	Enabled       *bool
	// UniqueURL refuses a new URL with ErrConflict when another agent has
	// the same URL (SameAgentURL).
	UniqueURL bool
}

// Agents stores agent registrations, ordered by number.
type Agents interface {
	List(ctx context.Context) ([]Agent, error)
	Get(ctx context.Context, id string) (Agent, error)
	Create(ctx context.Context, in NewAgent) (Agent, error)
	Update(ctx context.Context, id string, p AgentPatch) (Agent, error)
	// Delete removes a user agent, every selection of it and every
	// user's access to it.
	Delete(ctx context.Context, id string) error
	// Credential returns the agent's token, for server code only.
	Credential(ctx context.Context, id string) (string, error)
	// SyncEnv makes the environment agents equal to in, in one
	// transaction: it adds and updates them, and deletes every
	// environment agent in leaves out, with its selections and grants.
	// User agents are never changed; an entry whose ID belongs to one is
	// ErrConflict and nothing is written. Kept agents keep their number,
	// status and last-seen time.
	SyncEnv(ctx context.Context, in []EnvAgent) (EnvSyncResult, error)
	// Bulk applies action to every agent in ids in one transaction. An
	// agent that does not exist (ErrNotFound) or comes from the
	// environment (ErrImmutable) fails alone and the others still change;
	// any other error rolls the whole call back. The outcomes are in the
	// order of ids.
	Bulk(ctx context.Context, action BulkAction, ids []string) ([]BulkOutcome, error)
	// Import registers user agents in one transaction, in order. An
	// entry whose URL matches a registered agent or an earlier entry
	// (SameAgentURL) is a conflict: it fails with ErrConflict naming that
	// agent, or with Replace updates the registered user agent instead
	// (name, enabled and description, and the token when the entry has
	// one). An environment agent is never replaced (ErrImmutable). An
	// entry that is not valid fails with ErrInvalid. With DryRun nothing
	// is written and the outcomes are what the import would do.
	Import(ctx context.Context, in []NewAgent, o ImportOptions) ([]ImportOutcome, error)
}

// BulkAction is what Agents.Bulk does to each agent.
type BulkAction string

// The actions of Agents.Bulk.
const (
	BulkEnable  BulkAction = "enable"
	BulkDisable BulkAction = "disable"
	BulkDelete  BulkAction = "delete"
)

// BulkOutcome is the result of Agents.Bulk for one agent; Err is nil when
// the action succeeded.
type BulkOutcome struct {
	ID  string
	Err error
}

// ImportOptions say how Agents.Import treats conflicts.
type ImportOptions struct {
	Replace bool
	DryRun  bool
}

// ImportOutcome is the result of Agents.Import for one entry. ID is the
// agent created or replaced, or the one a conflict is with. Err is nil
// when the entry was created or replaced.
type ImportOutcome struct {
	Index    int
	ID       string
	Replaced bool
	Err      error
}

// EnvAgent is an agent defined in the environment, the input to
// Agents.SyncEnv. Token is a credential: never log it.
type EnvAgent struct {
	ID          string
	Name        string
	URL         string
	Token       string
	Location    string // empty means "on-site"
	Description string
	Tags        []string
}

// EnvSyncResult lists the IDs SyncEnv changed. It never holds a token.
type EnvSyncResult struct {
	Added   []string
	Updated []string
	Removed []string
	// ClearedSelections counts users who had a removed agent selected.
	// It is taken out of their selection; nothing takes its place.
	ClearedSelections int
}

// Selection keeps each user's selected agents. Removing an agent removes
// it from every selection; the rest of each selection stays.
type Selection interface {
	// Get returns ErrNotFound when the user never set a selection or
	// cleared it.
	Get(ctx context.Context, userID string) (AgentSelection, error)
	// Set replaces the user's selection with agentIDs, in that order; an
	// empty list is a selection of no agent. An agent that does not exist
	// is ErrNotFound and nothing changes.
	Set(ctx context.Context, userID string, agentIDs []string) (AgentSelection, error)
	Clear(ctx context.Context, userID string) error
}

// AgentSelection is a user's selected agents, in the order set.
type AgentSelection struct {
	AgentIDs  []string
	UpdatedAt time.Time
}

// Destination types.
const (
	DestinationDiscord  = "discord"
	DestinationTelegram = "telegram"
	DestinationWebhook  = "webhook"
	DestinationSlack    = "slack"
	DestinationApprise  = "apprise"
)

// Destination is where alert notifications go.
type Destination struct {
	ID   string
	Name string
	Type string
	// URL holds the destination's secret: the webhook URL, or the
	// Telegram bot token, sealed under the key SecretKeyID names. With
	// SecretKeyID empty it is the plain value, as written by a test.
	URL         string
	Enabled     bool
	Description string
	// ChatID is the Telegram chat; empty for other types.
	ChatID string
	// SecretKeyID names the key URL is sealed under; empty when it is
	// not sealed.
	SecretKeyID string
	// Target is the redacted target shown in the API, such as the
	// webhook host; it never holds a secret.
	Target    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// DestinationInput is the input to create or replace a destination.
type DestinationInput struct {
	// ID is the new destination's ID for Create, so a secret can be
	// sealed to it before it is stored; empty picks one. Update ignores
	// it.
	ID          string
	Name        string
	Type        string
	URL         string
	Enabled     bool
	Description string
	ChatID      string
	SecretKeyID string
	Target      string
}

// Destinations stores notification destinations.
type Destinations interface {
	List(ctx context.Context) ([]Destination, error)
	Get(ctx context.Context, id string) (Destination, error)
	Create(ctx context.Context, in DestinationInput) (Destination, error)
	Update(ctx context.Context, id string, in DestinationInput) (Destination, error)
	Delete(ctx context.Context, id string) error
	// SecretsNotUnder counts destinations whose secret is sealed under a
	// key other than keyID; "" counts every sealed secret.
	SecretsNotUnder(ctx context.Context, keyID string) (int, error)
}

// Rule trigger types and condition operators.
const (
	TriggerInterval     = "interval"
	TriggerThreshold    = "threshold"
	TriggerDailySummary = "daily_summary"
	ConditionAny        = "any"
	ConditionAll        = "all"
)

// RuleParameter is one metric a rule checks. Order is kept.
type RuleParameter struct {
	Parameter string
	Enabled   bool
	Limit     *int64
	Threshold *float64
}

// Rule is an alert rule.
type Rule struct {
	ID                    string
	Name                  string
	Description           string
	Enabled               bool
	AgentID               string // empty means every agent
	DestinationIDs        []string
	TriggerType           string
	Interval              string
	ScheduleTimeUTC       string
	SnapshotWindowMinutes int64
	ConditionOperator     string
	Parameters            []RuleParameter
	LastTriggeredAt       *time.Time
	LastEvaluatedAt       *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// RuleInput is the input to create or replace a rule. Update replaces the
// destinations and parameters as a whole.
type RuleInput struct {
	Name                  string
	Description           string
	Enabled               bool
	AgentID               string
	DestinationIDs        []string
	TriggerType           string
	Interval              string
	ScheduleTimeUTC       string
	SnapshotWindowMinutes int64  // zero means 5
	ConditionOperator     string // empty means "any"
	Parameters            []RuleParameter
}

// AlertRules stores alert rules with their destinations and parameters.
type AlertRules interface {
	List(ctx context.Context) ([]Rule, error)
	Get(ctx context.Context, id string) (Rule, error)
	Create(ctx context.Context, in RuleInput) (Rule, error)
	Update(ctx context.Context, id string, in RuleInput) (Rule, error)
	Delete(ctx context.Context, id string) error
	// MarkEvaluated records an evaluation; triggered is nil when the rule
	// did not fire.
	MarkEvaluated(ctx context.Context, id string, evaluated time.Time, triggered *time.Time) error
}

// Delivery statuses.
const (
	DeliverySuccess = "success"
	DeliveryFailed  = "failed"
)

// Delivery is one notification attempt. RuleID and DestinationID become
// empty when the rule or destination is deleted.
type Delivery struct {
	ID            string
	RuleID        string
	DestinationID string
	AgentID       string
	Status        string
	ErrorMessage  string
	Payload       string
	CreatedAt     time.Time
}

// HistoryQuery filters DeliveryHistory.List. Limit zero means 100.
type HistoryQuery struct {
	RuleID string
	Before *time.Time
	Limit  int
}

// DeliveryHistory keeps notification attempts, newest first.
type DeliveryHistory interface {
	Append(ctx context.Context, d Delivery) (Delivery, error)
	List(ctx context.Context, q HistoryQuery) ([]Delivery, error)
	// Prune deletes attempts created before cutoff and returns the count.
	Prune(ctx context.Context, cutoff time.Time) (int64, error)
}

// Threshold is whether a rule's threshold is breached for one agent.
type Threshold struct {
	RuleID    string
	AgentID   string
	Breached  bool
	UpdatedAt time.Time
}

// ThresholdState stores threshold breach state per rule and agent.
type ThresholdState interface {
	// Get returns ErrNotFound when nothing was recorded.
	Get(ctx context.Context, ruleID, agentID string) (Threshold, error)
	Set(ctx context.Context, ruleID, agentID string, breached bool) error
	List(ctx context.Context, ruleID string) ([]Threshold, error)
}

// Snapshot is the metrics an alert evaluation saw for one window.
type Snapshot struct {
	ID          string
	RuleID      string
	AgentID     string
	MetricsJSON string
	WindowStart time.Time
	WindowEnd   time.Time
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

// Snapshots stores alert metric snapshots until they expire.
type Snapshots interface {
	Put(ctx context.Context, s Snapshot) (Snapshot, error)
	// ListForRule returns unexpired snapshots, newest window first.
	ListForRule(ctx context.Context, ruleID string, now time.Time) ([]Snapshot, error)
	PruneExpired(ctx context.Context, now time.Time) (int64, error)
}

// Settings stores server-wide settings as JSON values by key.
type Settings interface {
	// Get returns ErrNotFound when the key is unset.
	Get(ctx context.Context, key string) ([]byte, error)
	// Set stores a valid JSON value.
	Set(ctx context.Context, key string, value []byte) error
	Delete(ctx context.Context, key string) error
}

// Roles a user can hold. Their permissions are set by the role and
// permission work; setup only ever creates RoleAdmin.
const (
	RoleViewer   = "viewer"
	RoleOperator = "operator"
	RoleAdmin    = "admin"
)

// User is a local account. Its password hash is never part of it; read
// it with Users.Credential.
type User struct {
	ID                string
	Username          string
	DisplayName       *string
	Role              string
	Disabled          bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
	PasswordChangedAt time.Time
	LastSignInAt      *time.Time
	// SecondFactor is true when the user has a confirmed authenticator,
	// so sign-in asks for a code after the password.
	SecondFactor bool
}

// SetupState says whether the first administrator exists. CompletedAt and
// AdminUserID are zero until setup completes.
type SetupState struct {
	CompletedAt time.Time
	AdminUserID string
}

// Completed reports whether setup has completed.
func (s SetupState) Completed() bool { return !s.CompletedAt.IsZero() }

// NewAdmin is the input to Setup.Complete. PasswordHash is an encoded hash
// from the server's password hasher, never a password.
type NewAdmin struct {
	Username     string
	PasswordHash string
}

// Setup keeps the one-time enrollment of the first administrator.
type Setup interface {
	// State returns the current setup state.
	State(ctx context.Context) (SetupState, error)
	// Complete creates the first administrator and marks setup complete in
	// one transaction. It returns ErrConflict when setup already completed,
	// including when another caller completed it first, and creates nothing.
	Complete(ctx context.Context, in NewAdmin) (User, error)
}

// UserCredential is a user with its encoded password hash, for sign-in
// and password checks only.
type UserCredential struct {
	User         User
	PasswordHash string
}

// NewUser is the input to Users.Create. PasswordHash is an encoded hash,
// never a password.
type NewUser struct {
	Username     string
	DisplayName  *string
	Role         string
	PasswordHash string
}

// UserPatch changes the fields it sets. A new password hash, a new role or
// disabling the user also revokes the user's sessions in the same
// transaction, except KeepSessionID when set.
type UserPatch struct {
	// SetDisplayName applies DisplayName, where nil removes the name.
	SetDisplayName bool
	DisplayName    *string
	Role           *string
	Disabled       *bool
	PasswordHash   *string
	KeepSessionID  string
}

// Users stores local accounts. The last enabled administrator can't be
// demoted, disabled or deleted: those writes return ErrConflict.
type Users interface {
	// List returns up to limit users ordered by username, starting after
	// the username after ("" for the first page).
	List(ctx context.Context, after string, limit int) ([]User, error)
	Get(ctx context.Context, id string) (User, error)
	// Credential finds a user by username.
	Credential(ctx context.Context, username string) (UserCredential, error)
	// CredentialByID finds a user by ID.
	CredentialByID(ctx context.Context, id string) (UserCredential, error)
	// Create returns ErrConflict when the username is taken.
	Create(ctx context.Context, in NewUser) (User, error)
	Update(ctx context.Context, id string, p UserPatch) (User, error)
	// Delete removes the user, its sessions and its agent selection.
	Delete(ctx context.Context, id string) error
	// RecordSignIn sets the last sign-in time and, when rehash is not
	// empty, replaces the password hash without revoking any session.
	RecordSignIn(ctx context.Context, id string, at time.Time, rehash string) error
}

// Session kinds.
const (
	SessionWeb    = "web"
	SessionDevice = "device"
)

// Session is a server-side sign-in. Only the SHA-256 of its secret is
// stored; the secret itself lives in the client's cookie.
type Session struct {
	ID                string
	UserID            string
	Kind              string
	DeviceLabel       string
	CreatedAt         time.Time
	LastSeenAt        time.Time
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
	IPPrefix          string
	UserAgent         string
	RevokedAt         *time.Time
}

// ExpiresAt is when the session ends unless it is used again: the
// earlier of its idle and absolute expiry.
func (s Session) ExpiresAt() time.Time {
	if s.IdleExpiresAt.Before(s.AbsoluteExpiresAt) {
		return s.IdleExpiresAt
	}
	return s.AbsoluteExpiresAt
}

// Live reports whether the session is neither revoked nor expired at now.
func (s Session) Live(now time.Time) bool {
	return s.RevokedAt == nil && now.Before(s.ExpiresAt())
}

// NewSession is the input to Sessions.Create. IDHash is the hex SHA-256 of
// the secret.
type NewSession struct {
	IDHash            string
	UserID            string
	Kind              string // empty means SessionWeb
	DeviceLabel       string
	CreatedAt         time.Time
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
	IPPrefix          string
	UserAgent         string
}

// Sessions stores sign-in sessions.
type Sessions interface {
	Create(ctx context.Context, in NewSession) (Session, error)
	// Lookup finds a session by the hash of its secret, with its user,
	// revoked or not. The caller checks Live and the user's state.
	Lookup(ctx context.Context, idHash string) (Session, User, error)
	// Touch records use: the last-seen time and the new idle expiry.
	Touch(ctx context.Context, id string, lastSeen, idleExpires time.Time) error
	// List returns the user's live sessions at now, newest first.
	List(ctx context.Context, userID string, now time.Time) ([]Session, error)
	// Revoke ends one unrevoked session of the user; ErrNotFound when it
	// is not one.
	Revoke(ctx context.Context, userID, id string, at time.Time) error
	// RevokeUser ends every unrevoked session of the user except keep and
	// returns how many it ended.
	RevokeUser(ctx context.Context, userID, keep string, at time.Time) (int64, error)
	// Prune deletes sessions that expired or were revoked before cutoff.
	Prune(ctx context.Context, cutoff time.Time) (int64, error)
}

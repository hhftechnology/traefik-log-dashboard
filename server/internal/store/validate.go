package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// The checks below are shared so every engine accepts and refuses the same
// input. Each returns an error wrapping ErrInvalid.

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// NewID returns prefix followed by 16 random hex digits.
func NewID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// ValidateAgent checks the fields every agent row must have.
func ValidateAgent(name, url, location string, source AgentSource) error {
	switch {
	case strings.TrimSpace(name) == "":
		return invalid("agent name is empty")
	case strings.TrimSpace(url) == "":
		return invalid("agent URL is empty")
	case location != "on-site" && location != "off-site":
		return invalid("agent location %q", location)
	case source != SourceUser && source != SourceEnv:
		return invalid("agent source %q", source)
	}
	return nil
}

// NormalizeNewAgent fills an Agents.Create input's default source and
// location and checks it. It returns a copy.
func NormalizeNewAgent(in NewAgent) (NewAgent, error) {
	if in.Source == "" {
		in.Source = SourceUser
	}
	if in.Location == "" {
		in.Location = "on-site"
	}
	in.Tags = append([]string(nil), in.Tags...)
	if err := ValidateAgent(in.Name, in.URL, in.Location, in.Source); err != nil {
		return NewAgent{}, err
	}
	if in.Source == SourceEnv && in.Disabled {
		return NewAgent{}, invalid("environment agents are always enabled")
	}
	return in, nil
}

// MaxSelection is how many agents one selection may hold.
const MaxSelection = 100

// NormalizeSelection checks an Selection.Set input: a user, and at most
// MaxSelection distinct agent IDs. It returns a copy, never nil.
func NormalizeSelection(userID string, agentIDs []string) ([]string, error) {
	if userID == "" {
		return nil, invalid("user ID is empty")
	}
	if len(agentIDs) > MaxSelection {
		return nil, invalid("a selection holds at most %d agents", MaxSelection)
	}
	out := make([]string, 0, len(agentIDs))
	for _, id := range agentIDs {
		if id == "" || slices.Contains(out, id) {
			return nil, invalid("selection agent IDs must be distinct and not empty")
		}
		out = append(out, id)
	}
	return out, nil
}

// MaxBulk is how many agents one Agents.Bulk call may name.
const MaxBulk = 100

// ValidateBulk checks an Agents.Bulk input: a known action and 1 to
// MaxBulk distinct agent IDs.
func ValidateBulk(action BulkAction, ids []string) error {
	switch action {
	case BulkEnable, BulkDisable, BulkDelete:
	default:
		return invalid("bulk action %q", action)
	}
	if len(ids) == 0 || len(ids) > MaxBulk {
		return invalid("a bulk action names 1 to %d agents", MaxBulk)
	}
	for i, id := range ids {
		if id == "" || slices.Contains(ids[:i], id) {
			return invalid("bulk agent IDs must be distinct and not empty")
		}
	}
	return nil
}

// NormalizeImportEntry checks one Agents.Import entry. Imported agents
// are user agents with a store-assigned ID, so an entry may not name an
// ID or another source.
func NormalizeImportEntry(in NewAgent) (NewAgent, error) {
	if in.ID != "" || (in.Source != "" && in.Source != SourceUser) {
		return NewAgent{}, invalid("an imported agent gets its ID from the store and is a user agent")
	}
	return NormalizeNewAgent(in)
}

// ChangesRegistration reports whether p changes more than the health
// fields (Status and LastSeen), which every agent accepts.
func (p AgentPatch) ChangesRegistration() bool {
	return p.Name != nil || p.URL != nil || p.ConfiguredURL != nil || p.Token != nil ||
		p.Location != nil || p.Description != nil || p.Tags != nil || p.Enabled != nil
}

// SameAgentURL reports whether two agent URLs name the same agent: equal
// once the scheme and host are lower case and trailing slashes are gone.
func SameAgentURL(a, b string) bool { return agentURLKey(a) == agentURLKey(b) }

func agentURLKey(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw
	}
	host, path, _ := strings.Cut(rest, "/")
	key := strings.ToLower(scheme) + "://" + strings.ToLower(host)
	if path != "" {
		key += "/" + path
	}
	return key
}

// NormalizeEnvAgents fills each entry's default location and checks the
// whole input to Agents.SyncEnv: valid IDs, no ID twice, and the fields
// every agent row needs. It returns a copy; in is not changed.
func NormalizeEnvAgents(in []EnvAgent) ([]EnvAgent, error) {
	out := make([]EnvAgent, len(in))
	seen := make(map[string]bool, len(in))
	for i, a := range in {
		if a.Location == "" {
			a.Location = "on-site"
		}
		a.Tags = append([]string(nil), a.Tags...)
		switch {
		case !validResourceID(a.ID):
			return nil, invalid("environment agent ID %q", a.ID)
		case seen[a.ID]:
			return nil, invalid("environment agent ID %q appears twice", a.ID)
		}
		if err := ValidateAgent(a.Name, a.URL, a.Location, SourceEnv); err != nil {
			return nil, fmt.Errorf("environment agent %s: %w", a.ID, err)
		}
		seen[a.ID] = true
		out[i] = a
	}
	return out, nil
}

// ValidateDestination checks a destination input.
func ValidateDestination(in DestinationInput) error {
	switch {
	case strings.TrimSpace(in.Name) == "":
		return invalid("destination name is empty")
	case !knownDestinationType(in.Type):
		return invalid("destination type %q", in.Type)
	case strings.TrimSpace(in.URL) == "":
		return invalid("destination URL is empty")
	}
	return nil
}

// NormalizeRule fills defaults and checks a rule input.
func NormalizeRule(in RuleInput) (RuleInput, error) {
	if in.SnapshotWindowMinutes == 0 {
		in.SnapshotWindowMinutes = 5
	}
	if in.ConditionOperator == "" {
		in.ConditionOperator = ConditionAny
	}
	switch {
	case strings.TrimSpace(in.Name) == "":
		return in, invalid("rule name is empty")
	case in.TriggerType != TriggerInterval && in.TriggerType != TriggerThreshold && in.TriggerType != TriggerDailySummary:
		return in, invalid("trigger type %q", in.TriggerType)
	case in.ConditionOperator != ConditionAny && in.ConditionOperator != ConditionAll:
		return in, invalid("condition operator %q", in.ConditionOperator)
	case in.SnapshotWindowMinutes < 0:
		return in, invalid("snapshot window %d", in.SnapshotWindowMinutes)
	}
	seen := map[string]bool{}
	for _, id := range in.DestinationIDs {
		if seen[id] {
			return in, invalid("destination %q listed twice", id)
		}
		seen[id] = true
	}
	for _, p := range in.Parameters {
		if strings.TrimSpace(p.Parameter) == "" {
			return in, invalid("rule parameter name is empty")
		}
	}
	return in, nil
}

// ValidateDelivery checks a delivery record.
func ValidateDelivery(d Delivery) error {
	if d.Status != DeliverySuccess && d.Status != DeliveryFailed {
		return invalid("delivery status %q", d.Status)
	}
	return nil
}

// ValidateSetting checks a setting key and its JSON value.
func ValidateSetting(key string, value []byte) error {
	if strings.TrimSpace(key) == "" {
		return invalid("setting key is empty")
	}
	if !json.Valid(value) {
		return invalid("setting %q is not valid JSON", key)
	}
	return nil
}

// ValidateNewAdmin checks the first administrator before it is stored.
func ValidateNewAdmin(in NewAdmin) error {
	switch {
	case strings.TrimSpace(in.Username) == "" || utf8.RuneCountInString(in.Username) > 128:
		return invalid("username must be 1 to 128 characters")
	case in.PasswordHash == "":
		return invalid("password hash is empty")
	}
	return nil
}

// ValidateNewUser checks a user before it is stored.
func ValidateNewUser(in NewUser) error {
	if err := validUsername(in.Username); err != nil {
		return err
	}
	if err := validDisplayName(in.DisplayName); err != nil {
		return err
	}
	if err := validRole(in.Role); err != nil {
		return err
	}
	if in.PasswordHash == "" {
		return invalid("password hash is empty")
	}
	return nil
}

// ValidateUserPatch checks a user change before it is stored.
func ValidateUserPatch(p UserPatch) error {
	if p.SetDisplayName {
		if err := validDisplayName(p.DisplayName); err != nil {
			return err
		}
	}
	if p.Role != nil {
		if err := validRole(*p.Role); err != nil {
			return err
		}
	}
	if p.PasswordHash != nil && *p.PasswordHash == "" {
		return invalid("password hash is empty")
	}
	return nil
}

// ValidateNewSession checks a session before it is stored.
func ValidateNewSession(in NewSession) error {
	switch {
	case len(in.IDHash) != 64:
		return invalid("session ID hash must be 64 hex digits")
	case in.UserID == "":
		return invalid("session has no user")
	case in.Kind != "" && in.Kind != SessionWeb && in.Kind != SessionDevice:
		return invalid("session kind %q is unknown", in.Kind)
	case !in.CreatedAt.Before(in.IdleExpiresAt) || in.AbsoluteExpiresAt.Before(in.IdleExpiresAt):
		return invalid("session expiry must follow its creation, idle before absolute")
	case utf8.RuneCountInString(in.UserAgent) > 256 || utf8.RuneCountInString(in.DeviceLabel) > 128:
		return invalid("session user agent or device label is too long")
	}
	return nil
}

func validUsername(name string) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 128 || !utf8.ValidString(name) {
		return invalid("username must be 1 to 128 characters")
	}
	return nil
}

func validDisplayName(name *string) error {
	if name != nil && (utf8.RuneCountInString(*name) > 128 || !utf8.ValidString(*name)) {
		return invalid("display name must be at most 128 characters")
	}
	return nil
}

func validRole(role string) error {
	switch role {
	case RoleViewer, RoleOperator, RoleAdmin:
		return nil
	}
	return invalid("role %q is unknown", role)
}

// EnvAgentUnchanged reports whether the stored environment agent cur, with
// its token, already holds every field of e, so SyncEnv need not write it.
func EnvAgentUnchanged(cur Agent, token string, e EnvAgent) bool {
	return cur.Name == e.Name && cur.URL == e.URL && cur.ConfiguredURL == e.URL && token == e.Token &&
		cur.Location == e.Location && cur.Description == e.Description && slices.Equal(cur.Tags, e.Tags)
}

// knownDestinationType reports whether t is a destination type the store
// keeps.
func knownDestinationType(t string) bool {
	switch t {
	case DestinationDiscord, DestinationTelegram, DestinationWebhook, DestinationSlack, DestinationApprise:
		return true
	}
	return false
}

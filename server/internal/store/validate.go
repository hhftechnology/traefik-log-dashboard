package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// ValidateDestination checks a destination input.
func ValidateDestination(in DestinationInput) error {
	switch {
	case strings.TrimSpace(in.Name) == "":
		return invalid("destination name is empty")
	case in.Type != DestinationDiscord && in.Type != DestinationTelegram && in.Type != DestinationWebhook:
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

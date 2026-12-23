package identity

import (
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Password policy, after OWASP ASVS 5 (V6.2): a length floor that depends
// on whether the account has a second factor, a ceiling in bytes, and no
// composition rules.
const (
	// MinPasswordLen applies to accounts without a second factor, which
	// is every account until authenticator codes arrive (T09.3).
	MinPasswordLen = 15
	// MinPasswordLenWithSecondFactor applies once an account has one.
	MinPasswordLenWithSecondFactor = 8
)

// CheckPassword applies the password policy to a new password. Lengths
// count characters, the ceiling counts bytes. The error wraps
// ErrInvalidInput and its text holds no part of the password.
func CheckPassword(password string, secondFactor bool) error {
	minLen := MinPasswordLen
	if secondFactor {
		minLen = MinPasswordLenWithSecondFactor
	}
	switch {
	case !utf8.ValidString(password):
		return fmt.Errorf("%w: the password must be UTF-8", ErrInvalidInput)
	case len(password) > MaxPasswordBytes:
		return fmt.Errorf("%w: the password must be at most %d bytes", ErrInvalidInput, MaxPasswordBytes)
	case utf8.RuneCountInString(password) < minLen:
		return fmt.Errorf("%w: the password must be at least %d characters", ErrInvalidInput, minLen)
	}
	return nil
}

// rolePermissions mirrors x-permissions in api/openapi.yaml. The role and
// permission work (T09.6) replaces it with the policy engine; until then
// only these fixed sets apply and no user has extra grants.
var rolePermissions = map[string][]string{
	store.RoleViewer: {
		"account:read", "account:write", "agents:read", "alerts:read", "geography:read",
		"logs:read", "metrics:read", "system:read",
	},
	store.RoleOperator: {
		"account:read", "account:write", "agents:read", "alerts:read", "alerts:write", "geography:read",
		"logs:read", "metrics:read", "notifications:read", "system:read",
	},
	store.RoleAdmin: {
		"account:read", "account:write", "agents:read", "agents:write", "alerts:read", "alerts:write",
		"geography:read", "log-files:read", "logs:read", "metrics:read", "notifications:read",
		"notifications:write", "settings:read", "settings:write", "system:read", "users:read", "users:write",
	},
}

// Permissions returns the permissions a role holds, sorted. An unknown
// role holds none.
func Permissions(role string) []string {
	return slices.Clone(rolePermissions[role])
}

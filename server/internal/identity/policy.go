package identity

import (
	"fmt"
	"unicode/utf8"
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

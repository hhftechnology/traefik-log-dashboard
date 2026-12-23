package store

import (
	"context"
	"time"
)

// RecoveryCodeCount is how many recovery codes a user holds after
// enrollment or regeneration.
const RecoveryCodeCount = 10

// TOTP is a user's authenticator enrollment. The secret is stored only
// encrypted, under the key named by KeyID; the key itself is never in the
// store. A confirmed enrollment and a pending one (a new authenticator
// that has not yet shown one valid code) can exist side by side: the
// pending one replaces the confirmed one only once it is confirmed.
type TOTP struct {
	UserID string
	// SecretCiphertext and KeyID are "" while nothing is confirmed.
	SecretCiphertext string
	KeyID            string
	ConfirmedAt      *time.Time
	// LastStep is the last accepted time step; a code at or before it is
	// a replay and is refused.
	LastStep int64
	// PendingCiphertext and PendingKeyID are "" when no enrollment waits
	// for confirmation.
	PendingCiphertext string
	PendingKeyID      string
	PendingCreatedAt  *time.Time
	// RecoveryCodeUsedAt is when a recovery code was last used, so the
	// account can show it.
	RecoveryCodeUsedAt *time.Time
}

// Confirmed reports whether the user signs in with an authenticator.
func (t TOTP) Confirmed() bool { return t.ConfirmedAt != nil && t.SecretCiphertext != "" }

// SecondFactors stores authenticator enrollments and recovery codes.
// Recovery codes are stored as the hex SHA-256 of the normalized code,
// never as the code.
type SecondFactors interface {
	// TOTP returns the user's enrollment; ErrNotFound when it has none.
	TOTP(ctx context.Context, userID string) (TOTP, error)
	// BeginTOTP records a pending enrollment, replacing any earlier
	// pending one and leaving a confirmed one in place. ErrNotFound when
	// the user does not exist.
	BeginTOTP(ctx context.Context, userID, ciphertext, keyID string, at time.Time) error
	// ConfirmTOTP makes the pending enrollment the user's authenticator,
	// with step as the last accepted step, and replaces the recovery codes
	// with codeHashes, in one transaction. It returns ErrConflict when the
	// pending ciphertext is no longer the one given (another enrollment
	// started meanwhile) and ErrNotFound when nothing is pending.
	ConfirmTOTP(ctx context.Context, userID, pendingCiphertext string, step int64, at time.Time, codeHashes []string) error
	// AcceptTOTPStep records step as the last accepted one when it is
	// later than the one stored. It returns ErrConflict for a step at or
	// before it (a replay, or another request that used the same code
	// first) and ErrNotFound when the user has no confirmed authenticator.
	AcceptTOTPStep(ctx context.Context, userID string, step int64) error
	// DisableTOTP removes the enrollment, confirmed or pending, and every
	// recovery code. ErrNotFound when there was nothing to remove.
	DisableTOTP(ctx context.Context, userID string) error
	// ReplaceRecoveryCodes deletes the user's recovery codes and stores
	// codeHashes. ErrNotFound when the user has no confirmed
	// authenticator.
	ReplaceRecoveryCodes(ctx context.Context, userID string, codeHashes []string, at time.Time) error
	// UseRecoveryCode marks one unused code as used and records the time
	// on the enrollment. Exactly one of any number of concurrent callers
	// with the same code succeeds; the others, and any caller with a used
	// or unknown code, get ErrNotFound.
	UseRecoveryCode(ctx context.Context, userID, codeHash string, at time.Time) error
	// RecoveryCodesLeft counts the user's unused recovery codes.
	RecoveryCodesLeft(ctx context.Context, userID string) (int, error)
	// SecretsNotUnder counts enrollments, confirmed or pending, whose
	// secret is encrypted under a key other than keyID; with keyID "" it
	// counts every enrollment. A count above zero means those secrets
	// can't be read with the key the server holds.
	SecretsNotUnder(ctx context.Context, keyID string) (int, error)
}

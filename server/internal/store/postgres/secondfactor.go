package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type secondFactors struct{ s *Store }

// SecondFactors returns the authenticator enrollments and recovery codes.
func (s *Store) SecondFactors() store.SecondFactors { return secondFactors{s} }

func (x secondFactors) TOTP(ctx context.Context, userID string) (store.TOTP, error) {
	var (
		t                                    = store.TOTP{UserID: userID}
		secret, key, pending, pendingKey     *string
		confirmed, pendingCreated, recovered *time.Time
	)
	err := x.s.pool.QueryRow(ctx, `SELECT secret_ciphertext, key_id, confirmed_at, last_step,
		pending_ciphertext, pending_key_id, pending_created_at, recovery_code_used_at
		FROM user_totp WHERE user_id = $1`, userID).
		Scan(&secret, &key, &confirmed, &t.LastStep, &pending, &pendingKey, &pendingCreated, &recovered)
	if err != nil {
		return store.TOTP{}, mapErr(err)
	}
	t.SecretCiphertext, t.KeyID = deref(secret), deref(key)
	t.PendingCiphertext, t.PendingKeyID = deref(pending), deref(pendingKey)
	t.ConfirmedAt, t.PendingCreatedAt, t.RecoveryCodeUsedAt = utcPtr(confirmed), utcPtr(pendingCreated), utcPtr(recovered)
	return t, nil
}

func (x secondFactors) BeginTOTP(ctx context.Context, userID, ciphertext, keyID string, at time.Time) error {
	if ciphertext == "" || keyID == "" {
		return fmt.Errorf("%w: an enrollment needs a ciphertext and a key ID", store.ErrInvalid)
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO user_totp (user_id, pending_ciphertext, pending_key_id, pending_created_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (user_id) DO UPDATE SET pending_ciphertext = excluded.pending_ciphertext,
				pending_key_id = excluded.pending_key_id, pending_created_at = excluded.pending_created_at`,
			userID, ciphertext, keyID, utc(at))
		return err
	})
}

func (x secondFactors) ConfirmTOTP(ctx context.Context, userID, pendingCiphertext string, step int64, at time.Time, codeHashes []string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		var pending *string
		if err := tx.QueryRow(ctx, `SELECT pending_ciphertext FROM user_totp WHERE user_id = $1 FOR UPDATE`, userID).
			Scan(&pending); err != nil {
			return err
		}
		switch {
		case pending == nil:
			return pgx.ErrNoRows
		case *pending != pendingCiphertext:
			return fmt.Errorf("%w: another enrollment started", store.ErrConflict)
		}
		if _, err := tx.Exec(ctx, `UPDATE user_totp SET secret_ciphertext = pending_ciphertext,
			key_id = pending_key_id, confirmed_at = $1, last_step = $2, pending_ciphertext = NULL,
			pending_key_id = NULL, pending_created_at = NULL WHERE user_id = $3`, utc(at), step, userID); err != nil {
			return err
		}
		return replaceCodes(ctx, tx, userID, codeHashes, at)
	})
}

func replaceCodes(ctx context.Context, tx pgx.Tx, userID string, codeHashes []string, at time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, h := range codeHashes {
		if _, err := tx.Exec(ctx, `INSERT INTO recovery_codes (user_id, code_hash, created_at) VALUES ($1, $2, $3)`,
			userID, h, utc(at)); err != nil {
			return err
		}
	}
	return nil
}

// AcceptTOTPStep's conditional update takes the row lock, so of two
// requests with the same code the second sees the first one's step and
// changes nothing.
func (x secondFactors) AcceptTOTPStep(ctx context.Context, userID string, step int64) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE user_totp SET last_step = $1
			WHERE user_id = $2 AND confirmed_at IS NOT NULL AND last_step < $1`, step, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var confirmed bool
		err = tx.QueryRow(ctx, `SELECT confirmed_at IS NOT NULL FROM user_totp WHERE user_id = $1`, userID).Scan(&confirmed)
		switch {
		case err != nil:
			return err
		case !confirmed:
			return pgx.ErrNoRows
		}
		return fmt.Errorf("%w: the code was already used", store.ErrConflict)
	})
}

func (x secondFactors) DisableTOTP(ctx context.Context, userID string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1`, userID); err != nil {
			return err
		}
		return affected(tx.Exec(ctx, `DELETE FROM user_totp WHERE user_id = $1`, userID))
	})
}

func (x secondFactors) ReplaceRecoveryCodes(ctx context.Context, userID string, codeHashes []string, at time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		var confirmed bool
		if err := tx.QueryRow(ctx, `SELECT confirmed_at IS NOT NULL FROM user_totp WHERE user_id = $1 FOR UPDATE`, userID).
			Scan(&confirmed); err != nil {
			return err
		}
		if !confirmed {
			return pgx.ErrNoRows
		}
		return replaceCodes(ctx, tx, userID, codeHashes, at)
	})
}

// UseRecoveryCode's conditional update takes the code's row lock: a
// concurrent caller waits, rereads used_at and changes no row.
func (x secondFactors) UseRecoveryCode(ctx context.Context, userID, codeHash string, at time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		if err := affected(tx.Exec(ctx, `UPDATE recovery_codes SET used_at = $1
			WHERE user_id = $2 AND code_hash = $3 AND used_at IS NULL`, utc(at), userID, codeHash)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE user_totp SET recovery_code_used_at = $1 WHERE user_id = $2`, utc(at), userID)
		return err
	})
}

func (x secondFactors) RecoveryCodesLeft(ctx context.Context, userID string) (int, error) {
	var n int
	err := x.s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL`, userID).Scan(&n)
	return n, mapErr(err)
}

func (x secondFactors) SecretsNotUnder(ctx context.Context, keyID string) (int, error) {
	var n int
	err := x.s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM user_totp
		WHERE (key_id IS NOT NULL AND key_id <> $1) OR (pending_key_id IS NOT NULL AND pending_key_id <> $1)`,
		keyID).Scan(&n)
	return n, mapErr(err)
}

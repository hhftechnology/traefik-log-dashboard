package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type secondFactors struct{ s *Store }

// SecondFactors returns the authenticator enrollments and recovery codes.
func (s *Store) SecondFactors() store.SecondFactors { return secondFactors{s} }

func (x secondFactors) TOTP(ctx context.Context, userID string) (store.TOTP, error) {
	var (
		t                                    = store.TOTP{UserID: userID}
		secret, key, pending, pendingKey     sql.NullString
		confirmed, pendingCreated, recovered sql.NullString
	)
	err := x.s.r.QueryRowContext(ctx, `SELECT secret_ciphertext, key_id, confirmed_at, last_step,
		pending_ciphertext, pending_key_id, pending_created_at, recovery_code_used_at
		FROM user_totp WHERE user_id = ?`, userID).
		Scan(&secret, &key, &confirmed, &t.LastStep, &pending, &pendingKey, &pendingCreated, &recovered)
	if err != nil {
		return store.TOTP{}, mapErr(err)
	}
	t.SecretCiphertext, t.KeyID = secret.String, key.String
	t.PendingCiphertext, t.PendingKeyID = pending.String, pendingKey.String
	if t.ConfirmedAt, err = parseTimePtr(confirmed); err == nil {
		if t.PendingCreatedAt, err = parseTimePtr(pendingCreated); err == nil {
			t.RecoveryCodeUsedAt, err = parseTimePtr(recovered)
		}
	}
	if err != nil {
		return store.TOTP{}, fmt.Errorf("%w: user_totp: %v", store.ErrUnavailable, err)
	}
	return t, nil
}

func (x secondFactors) BeginTOTP(ctx context.Context, userID, ciphertext, keyID string, at time.Time) error {
	if ciphertext == "" || keyID == "" {
		return fmt.Errorf("%w: an enrollment needs a ciphertext and a key ID", store.ErrInvalid)
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO user_totp (user_id, pending_ciphertext, pending_key_id, pending_created_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET pending_ciphertext = excluded.pending_ciphertext,
				pending_key_id = excluded.pending_key_id, pending_created_at = excluded.pending_created_at`,
			userID, ciphertext, keyID, fmtTime(at))
		return err
	})
}

func (x secondFactors) ConfirmTOTP(ctx context.Context, userID, pendingCiphertext string, step int64, at time.Time, codeHashes []string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		var pending sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT pending_ciphertext FROM user_totp WHERE user_id = ?`, userID).
			Scan(&pending); err != nil {
			return err
		}
		switch {
		case !pending.Valid:
			return sql.ErrNoRows
		case pending.String != pendingCiphertext:
			return fmt.Errorf("%w: another enrollment started", store.ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE user_totp SET secret_ciphertext = pending_ciphertext,
			key_id = pending_key_id, confirmed_at = ?, last_step = ?, pending_ciphertext = NULL,
			pending_key_id = NULL, pending_created_at = NULL WHERE user_id = ?`, fmtTime(at), step, userID); err != nil {
			return err
		}
		return replaceCodes(ctx, tx, userID, codeHashes, at)
	})
}

func replaceCodes(ctx context.Context, tx *sql.Tx, userID string, codeHashes []string, at time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, h := range codeHashes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`,
			userID, h, fmtTime(at)); err != nil {
			return err
		}
	}
	return nil
}

func (x secondFactors) AcceptTOTPStep(ctx context.Context, userID string, step int64) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE user_totp SET last_step = ?
			WHERE user_id = ? AND confirmed_at IS NOT NULL AND last_step < ?`, step, userID, step)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 1 {
			return err
		}
		var confirmed bool
		err = tx.QueryRowContext(ctx, `SELECT confirmed_at IS NOT NULL FROM user_totp WHERE user_id = ?`, userID).Scan(&confirmed)
		switch {
		case err != nil:
			return err
		case !confirmed:
			return sql.ErrNoRows
		}
		return fmt.Errorf("%w: the code was already used", store.ErrConflict)
	})
}

func (x secondFactors) DisableTOTP(ctx context.Context, userID string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `DELETE FROM user_totp WHERE user_id = ?`, userID))
	})
}

func (x secondFactors) ReplaceRecoveryCodes(ctx context.Context, userID string, codeHashes []string, at time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_totp
			WHERE user_id = ? AND confirmed_at IS NOT NULL`, userID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		return replaceCodes(ctx, tx, userID, codeHashes, at)
	})
}

// UseRecoveryCode relies on SQLite's single writer: the conditional
// update and its row count run in one write transaction, so a second
// caller with the same code finds it used.
func (x secondFactors) UseRecoveryCode(ctx context.Context, userID, codeHash string, at time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		if err := affected(tx.ExecContext(ctx, `UPDATE recovery_codes SET used_at = ?
			WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`, fmtTime(at), userID, codeHash)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE user_totp SET recovery_code_used_at = ? WHERE user_id = ?`, fmtTime(at), userID)
		return err
	})
}

func (x secondFactors) RecoveryCodesLeft(ctx context.Context, userID string) (int, error) {
	var n int
	err := x.s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&n)
	return n, mapErr(err)
}

func (x secondFactors) SecretsNotUnder(ctx context.Context, keyID string) (int, error) {
	var n int
	err := x.s.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_totp
		WHERE (key_id IS NOT NULL AND key_id <> ?) OR (pending_key_id IS NOT NULL AND pending_key_id <> ?)`,
		keyID, keyID).Scan(&n)
	return n, mapErr(err)
}

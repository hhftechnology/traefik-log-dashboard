package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type oidcStore struct{ s *Store }

// OIDC returns provider identities and pending OpenID Connect sign-ins.
func (s *Store) OIDC() store.OIDC { return oidcStore{s} }

func (x oidcStore) CreatePending(ctx context.Context, p store.OIDCPending) error {
	if err := store.ValidateOIDCPending(p); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO oidc_pending (state_hash, binding_hash, nonce, pkce_verifier,
			return_to, client_kind, app_challenge, app_redirect, app_state, link_user_id, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.StateHash, p.BindingHash, p.Nonce, p.PKCEVerifier, orNull(p.ReturnTo), p.ClientKind,
			orNull(p.AppChallenge), orNull(p.AppRedirect), orNull(p.AppState), orNull(p.LinkUserID),
			fmtTime(p.CreatedAt), fmtTime(p.ExpiresAt))
		return err
	})
}

// TakePending deletes the row in the same transaction that reads it, so
// two callbacks with one state can't both get it.
func (x oidcStore) TakePending(ctx context.Context, stateHash string, now time.Time) (store.OIDCPending, error) {
	var p store.OIDCPending
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		var ret, chal, redir, state, link sql.NullString
		var created, expires string
		err := tx.QueryRowContext(ctx, `SELECT state_hash, binding_hash, nonce, pkce_verifier, return_to, client_kind,
			app_challenge, app_redirect, app_state, link_user_id, created_at, expires_at
			FROM oidc_pending WHERE state_hash = ?`, stateHash).Scan(&p.StateHash, &p.BindingHash, &p.Nonce,
			&p.PKCEVerifier, &ret, &p.ClientKind, &chal, &redir, &state, &link, &created, &expires)
		if err != nil {
			return err
		}
		if err := affected(tx.ExecContext(ctx, `DELETE FROM oidc_pending WHERE state_hash = ?`, stateHash)); err != nil {
			return err
		}
		p.ReturnTo, p.AppChallenge, p.AppRedirect, p.AppState, p.LinkUserID = ret.String, chal.String, redir.String, state.String, link.String
		if p.CreatedAt, err = parseTime(created); err == nil {
			p.ExpiresAt, err = parseTime(expires)
		}
		if err != nil {
			return fmt.Errorf("%w: oidc_pending: %v", store.ErrUnavailable, err)
		}
		return nil
	})
	if err != nil {
		return store.OIDCPending{}, err
	}
	if !now.Before(p.ExpiresAt) {
		return store.OIDCPending{}, fmt.Errorf("%w: pending sign-in expired", store.ErrNotFound)
	}
	return p, nil
}

const identityColumns = `i.issuer, i.subject, i.user_id, i.created_at, i.last_sign_in_at`

type identityRow struct {
	i          store.OIDCIdentity
	created    string
	lastSignIn sql.NullString
}

func (r *identityRow) dest() []any {
	return []any{&r.i.Issuer, &r.i.Subject, &r.i.UserID, &r.created, &r.lastSignIn}
}

func (r *identityRow) identity() (store.OIDCIdentity, error) {
	i := r.i
	var err error
	if i.CreatedAt, err = parseTime(r.created); err == nil {
		i.LastSignInAt, err = parseTimePtr(r.lastSignIn)
	}
	if err != nil {
		return store.OIDCIdentity{}, fmt.Errorf("%w: user_identities: %v", store.ErrUnavailable, err)
	}
	return i, nil
}

func (x oidcStore) Identity(ctx context.Context, issuer, subject string) (store.OIDCIdentity, store.User, error) {
	var ir identityRow
	var ur userRow
	err := x.s.r.QueryRowContext(ctx, `SELECT `+identityColumns+`, `+userColumns+`
		FROM user_identities i JOIN users u ON u.id = i.user_id WHERE i.issuer = ? AND i.subject = ?`,
		issuer, subject).Scan(append(ir.dest(), ur.dest()...)...)
	if err != nil {
		return store.OIDCIdentity{}, store.User{}, mapErr(err)
	}
	i, err := ir.identity()
	if err != nil {
		return store.OIDCIdentity{}, store.User{}, err
	}
	u, err := ur.user()
	return i, u, err
}

func (x oidcStore) Identities(ctx context.Context, userID string) ([]store.OIDCIdentity, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT `+identityColumns+` FROM user_identities i
		WHERE i.user_id = ? ORDER BY i.issuer, i.subject`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.OIDCIdentity
	for rows.Next() {
		var r identityRow
		if err := rows.Scan(r.dest()...); err != nil {
			return nil, mapErr(err)
		}
		i, err := r.identity()
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, mapErr(rows.Err())
}

func (x oidcStore) CreateUserWithIdentity(ctx context.Context, in store.NewUser, issuer, subject string) (store.User, error) {
	if err := store.ValidateNewUser(in); err != nil {
		return store.User{}, err
	}
	if err := store.ValidateOIDCIdentity(issuer, subject); err != nil {
		return store.User{}, err
	}
	now := x.s.now().Truncate(time.Microsecond)
	u := store.User{ID: store.NewID("usr_"), Username: in.Username, DisplayName: in.DisplayName, Role: in.Role,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	// Audit events of this write name the new user.
	store.FillAuditTarget(ctx, u.ID)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, display_name, password_hash, role, disabled,
			created_at, updated_at, password_changed_at) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			u.ID, u.Username, in.DisplayName, in.PasswordHash, u.Role, fmtTime(now), fmtTime(now), fmtTime(now)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at)
			VALUES (?, ?, ?, ?)`, issuer, subject, u.ID, fmtTime(now))
		return err
	})
	if err != nil {
		return store.User{}, err
	}
	return u, nil
}

func (x oidcStore) Link(ctx context.Context, userID, issuer, subject string) (store.OIDCIdentity, error) {
	if err := store.ValidateOIDCIdentity(issuer, subject); err != nil {
		return store.OIDCIdentity{}, err
	}
	now := x.s.now().Truncate(time.Microsecond)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at)
			VALUES (?, ?, ?, ?)`, issuer, subject, userID, fmtTime(now))
		return err
	})
	if err != nil {
		return store.OIDCIdentity{}, err
	}
	return store.OIDCIdentity{UserID: userID, Issuer: issuer, Subject: subject, CreatedAt: now}, nil
}

func (x oidcStore) RecordSignIn(ctx context.Context, issuer, subject string, at time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		var userID string
		if err := tx.QueryRowContext(ctx, `SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?`,
			issuer, subject).Scan(&userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE user_identities SET last_sign_in_at = ? WHERE issuer = ? AND subject = ?`,
			fmtTime(at), issuer, subject); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `UPDATE users SET last_sign_in_at = ? WHERE id = ?`, fmtTime(at), userID))
	})
}

func (x oidcStore) CreateAppCode(ctx context.Context, c store.OIDCAppCode) error {
	if err := store.ValidateOIDCAppCode(c); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO oidc_app_codes (code_hash, user_id, app_challenge, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?)`, c.CodeHash, c.UserID, c.AppChallenge, fmtTime(c.CreatedAt), fmtTime(c.ExpiresAt))
		return err
	})
}

func (x oidcStore) TakeAppCode(ctx context.Context, codeHash string, now time.Time) (store.OIDCAppCode, error) {
	var c store.OIDCAppCode
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		var created, expires string
		if err := tx.QueryRowContext(ctx, `SELECT code_hash, user_id, app_challenge, created_at, expires_at
			FROM oidc_app_codes WHERE code_hash = ?`, codeHash).Scan(&c.CodeHash, &c.UserID, &c.AppChallenge,
			&created, &expires); err != nil {
			return err
		}
		if err := affected(tx.ExecContext(ctx, `DELETE FROM oidc_app_codes WHERE code_hash = ?`, codeHash)); err != nil {
			return err
		}
		var err error
		if c.CreatedAt, err = parseTime(created); err == nil {
			c.ExpiresAt, err = parseTime(expires)
		}
		if err != nil {
			return fmt.Errorf("%w: oidc_app_codes: %v", store.ErrUnavailable, err)
		}
		return nil
	})
	if err != nil {
		return store.OIDCAppCode{}, err
	}
	if !now.Before(c.ExpiresAt) {
		return store.OIDCAppCode{}, fmt.Errorf("%w: app code expired", store.ErrNotFound)
	}
	return c, nil
}

func (x oidcStore) Prune(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	at := fmtTime(now)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM oidc_pending WHERE expires_at <= ?`, `DELETE FROM oidc_app_codes WHERE expires_at <= ?`} {
			res, err := tx.ExecContext(ctx, q, at)
			if err != nil {
				return err
			}
			k, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += k
		}
		return nil
	})
	return n, err
}

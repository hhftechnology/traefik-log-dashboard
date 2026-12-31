package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type oidcStore struct{ s *Store }

// OIDC returns provider identities and pending OpenID Connect sign-ins.
func (s *Store) OIDC() store.OIDC { return oidcStore{s} }

func (x oidcStore) CreatePending(ctx context.Context, p store.OIDCPending) error {
	if err := store.ValidateOIDCPending(p); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO oidc_pending (state_hash, binding_hash, nonce, pkce_verifier,
			return_to, client_kind, app_challenge, app_redirect, app_state, link_user_id, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			p.StateHash, p.BindingHash, p.Nonce, p.PKCEVerifier, orNull(p.ReturnTo), p.ClientKind,
			orNull(p.AppChallenge), orNull(p.AppRedirect), orNull(p.AppState), orNull(p.LinkUserID),
			utc(p.CreatedAt), utc(p.ExpiresAt))
		return err
	})
}

// TakePending deletes and returns the row in one statement, so two
// callbacks with one state can't both get it.
func (x oidcStore) TakePending(ctx context.Context, stateHash string, now time.Time) (store.OIDCPending, error) {
	var p store.OIDCPending
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		var ret, chal, redir, state, link *string
		err := tx.QueryRow(ctx, `DELETE FROM oidc_pending WHERE state_hash = $1
			RETURNING state_hash, binding_hash, nonce, pkce_verifier, return_to, client_kind,
			app_challenge, app_redirect, app_state, link_user_id, created_at, expires_at`, stateHash).Scan(
			&p.StateHash, &p.BindingHash, &p.Nonce, &p.PKCEVerifier, &ret, &p.ClientKind, &chal, &redir, &state, &link,
			&p.CreatedAt, &p.ExpiresAt)
		p.ReturnTo, p.AppChallenge, p.AppRedirect, p.AppState, p.LinkUserID = deref(ret), deref(chal), deref(redir), deref(state), deref(link)
		return err
	})
	if err != nil {
		return store.OIDCPending{}, err
	}
	p.CreatedAt, p.ExpiresAt = utc(p.CreatedAt), utc(p.ExpiresAt)
	if !now.Before(p.ExpiresAt) {
		return store.OIDCPending{}, fmt.Errorf("%w: pending sign-in expired", store.ErrNotFound)
	}
	return p, nil
}

const identityColumns = `i.issuer, i.subject, i.user_id, i.created_at, i.last_sign_in_at`

func scanIdentity(dest *store.OIDCIdentity) []any {
	return []any{&dest.Issuer, &dest.Subject, &dest.UserID, &dest.CreatedAt, &dest.LastSignInAt}
}

func normalizeIdentity(i store.OIDCIdentity) store.OIDCIdentity {
	i.CreatedAt, i.LastSignInAt = utc(i.CreatedAt), utcPtr(i.LastSignInAt)
	return i
}

func (x oidcStore) Identity(ctx context.Context, issuer, subject string) (store.OIDCIdentity, store.User, error) {
	var i store.OIDCIdentity
	var ur userRow
	err := x.s.pool.QueryRow(ctx, `SELECT `+identityColumns+`, `+userColumns+`
		FROM user_identities i JOIN users u ON u.id = i.user_id WHERE i.issuer = $1 AND i.subject = $2`,
		issuer, subject).Scan(append(scanIdentity(&i), ur.dest()...)...)
	if err != nil {
		return store.OIDCIdentity{}, store.User{}, mapErr(err)
	}
	return normalizeIdentity(i), ur.user(), nil
}

func (x oidcStore) Identities(ctx context.Context, userID string) ([]store.OIDCIdentity, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT `+identityColumns+` FROM user_identities i
		WHERE i.user_id = $1 ORDER BY i.issuer, i.subject`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.OIDCIdentity
	for rows.Next() {
		var i store.OIDCIdentity
		if err := rows.Scan(scanIdentity(&i)...); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, normalizeIdentity(i))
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
	now := utc(x.s.now())
	u := store.User{ID: store.NewID("usr_"), Username: in.Username, DisplayName: in.DisplayName, Role: in.Role,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	// Audit events of this write name the new user.
	store.FillAuditTarget(ctx, u.ID)
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, username, display_name, password_hash, role, disabled,
			created_at, updated_at, password_changed_at) VALUES ($1, $2, $3, $4, $5, FALSE, $6, $6, $6)`,
			u.ID, u.Username, in.DisplayName, in.PasswordHash, u.Role, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at)
			VALUES ($1, $2, $3, $4)`, issuer, subject, u.ID, now)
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
	now := utc(x.s.now())
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at)
			VALUES ($1, $2, $3, $4)`, issuer, subject, userID, now)
		return err
	})
	if err != nil {
		return store.OIDCIdentity{}, err
	}
	return store.OIDCIdentity{UserID: userID, Issuer: issuer, Subject: subject, CreatedAt: now}, nil
}

func (x oidcStore) RecordSignIn(ctx context.Context, issuer, subject string, at time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		var userID string
		if err := tx.QueryRow(ctx, `UPDATE user_identities SET last_sign_in_at = $1
			WHERE issuer = $2 AND subject = $3 RETURNING user_id`, utc(at), issuer, subject).Scan(&userID); err != nil {
			return err
		}
		return affected(tx.Exec(ctx, `UPDATE users SET last_sign_in_at = $1 WHERE id = $2`, utc(at), userID))
	})
}

func (x oidcStore) CreateAppCode(ctx context.Context, c store.OIDCAppCode) error {
	if err := store.ValidateOIDCAppCode(c); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO oidc_app_codes (code_hash, user_id, app_challenge, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5)`, c.CodeHash, c.UserID, c.AppChallenge, utc(c.CreatedAt), utc(c.ExpiresAt))
		return err
	})
}

func (x oidcStore) TakeAppCode(ctx context.Context, codeHash string, now time.Time) (store.OIDCAppCode, error) {
	var c store.OIDCAppCode
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `DELETE FROM oidc_app_codes WHERE code_hash = $1
			RETURNING code_hash, user_id, app_challenge, created_at, expires_at`, codeHash).Scan(
			&c.CodeHash, &c.UserID, &c.AppChallenge, &c.CreatedAt, &c.ExpiresAt)
	})
	if err != nil {
		return store.OIDCAppCode{}, err
	}
	c.CreatedAt, c.ExpiresAt = utc(c.CreatedAt), utc(c.ExpiresAt)
	if !now.Before(c.ExpiresAt) {
		return store.OIDCAppCode{}, fmt.Errorf("%w: app code expired", store.ErrNotFound)
	}
	return c, nil
}

func (x oidcStore) Prune(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		for _, q := range []string{`DELETE FROM oidc_pending WHERE expires_at <= $1`, `DELETE FROM oidc_app_codes WHERE expires_at <= $1`} {
			tag, err := tx.Exec(ctx, q, utc(now))
			if err != nil {
				return err
			}
			n += tag.RowsAffected()
		}
		return nil
	})
	return n, err
}

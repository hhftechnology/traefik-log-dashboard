package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type apiTokens struct{ s *Store }

// APITokens returns the API tokens.
func (s *Store) APITokens() store.APITokens { return apiTokens{s} }

const tokenColumns = `t.id, t.user_id, t.name, t.scopes, t.agent_ids, t.created_at, t.expires_at,
	t.last_used_at, t.revoked_at`

// tokenRow holds the raw columns of tokenColumns.
type tokenRow struct {
	t                store.APIToken
	scopes           string
	agents           sql.NullString
	created, expires string
	used, revoked    sql.NullString
}

func (r *tokenRow) dest() []any {
	return []any{&r.t.ID, &r.t.UserID, &r.t.Name, &r.scopes, &r.agents, &r.created, &r.expires, &r.used, &r.revoked}
}

func (r *tokenRow) token() (store.APIToken, error) {
	t := r.t
	var agents *string
	if r.agents.Valid {
		agents = &r.agents.String
	}
	if err := store.DecodeTokenLists(&t, r.scopes, agents); err != nil {
		return store.APIToken{}, err
	}
	var err error
	if t.CreatedAt, err = parseTime(r.created); err == nil {
		if t.ExpiresAt, err = parseTime(r.expires); err == nil {
			if t.LastUsedAt, err = parseTimePtr(r.used); err == nil {
				t.RevokedAt, err = parseTimePtr(r.revoked)
			}
		}
	}
	if err != nil {
		return store.APIToken{}, fmt.Errorf("%w: api_tokens: %v", store.ErrUnavailable, err)
	}
	return t, nil
}

func (x apiTokens) Create(ctx context.Context, in store.NewAPIToken) (store.APIToken, error) {
	if err := store.ValidateNewAPIToken(in); err != nil {
		return store.APIToken{}, err
	}
	out := store.NewAPITokenRecord(in)
	scopes, agents := store.EncodeTokenLists(out)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO api_tokens (id, user_id, name, secret_hash, scopes, agent_ids,
			created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			out.ID, out.UserID, out.Name, in.SecretHash, scopes, agents, fmtTime(out.CreatedAt), fmtTime(out.ExpiresAt))
		return err
	})
	if err != nil {
		return store.APIToken{}, err
	}
	return out, nil
}

func (x apiTokens) Lookup(ctx context.Context, id string) (store.APIToken, string, store.User, error) {
	var tr tokenRow
	var ur userRow
	var hash string
	err := x.s.r.QueryRowContext(ctx, `SELECT `+tokenColumns+`, t.secret_hash, `+userColumns+`
		FROM api_tokens t JOIN users u ON u.id = t.user_id WHERE t.id = ?`, id).
		Scan(append(append(tr.dest(), &hash), ur.dest()...)...)
	if err != nil {
		return store.APIToken{}, "", store.User{}, mapErr(err)
	}
	t, err := tr.token()
	if err != nil {
		return store.APIToken{}, "", store.User{}, err
	}
	u, err := ur.user()
	return t, hash, u, err
}

func (x apiTokens) List(ctx context.Context, userID string, now time.Time) ([]store.APIToken, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT `+tokenColumns+` FROM api_tokens t
		WHERE t.user_id = ? AND t.revoked_at IS NULL AND t.expires_at > ?
		ORDER BY t.created_at DESC, t.id`, userID, fmtTime(now))
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.APIToken
	for rows.Next() {
		var r tokenRow
		if err := rows.Scan(r.dest()...); err != nil {
			return nil, mapErr(err)
		}
		v, err := r.token()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, mapErr(rows.Err())
}

func (x apiTokens) Touch(ctx context.Context, id string, at time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ?
			WHERE id = ? AND revoked_at IS NULL`, fmtTime(at), id))
	})
}

func (x apiTokens) Revoke(ctx context.Context, userID, id string, at time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ?
			WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, fmtTime(at), id, userID))
	})
}

func (x apiTokens) RevokeUser(ctx context.Context, userID string, at time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ?
			WHERE user_id = ? AND revoked_at IS NULL`, fmtTime(at), userID)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

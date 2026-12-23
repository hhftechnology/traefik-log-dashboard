package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type apiTokens struct{ s *Store }

// APITokens returns the API tokens.
func (s *Store) APITokens() store.APITokens { return apiTokens{s} }

const tokenColumns = `t.id, t.user_id, t.name, t.scopes, t.agent_ids, t.created_at, t.expires_at,
	t.last_used_at, t.revoked_at`

// tokenRow holds the raw columns of tokenColumns.
type tokenRow struct {
	t             store.APIToken
	scopes        string
	agents        *string
	used, revoked *time.Time
}

func (r *tokenRow) dest() []any {
	return []any{&r.t.ID, &r.t.UserID, &r.t.Name, &r.scopes, &r.agents, &r.t.CreatedAt, &r.t.ExpiresAt,
		&r.used, &r.revoked}
}

func (r *tokenRow) token() (store.APIToken, error) {
	t := r.t
	if err := store.DecodeTokenLists(&t, r.scopes, r.agents); err != nil {
		return store.APIToken{}, err
	}
	t.CreatedAt, t.ExpiresAt = utc(t.CreatedAt), utc(t.ExpiresAt)
	t.LastUsedAt, t.RevokedAt = utcPtr(r.used), utcPtr(r.revoked)
	return t, nil
}

func (x apiTokens) Create(ctx context.Context, in store.NewAPIToken) (store.APIToken, error) {
	if err := store.ValidateNewAPIToken(in); err != nil {
		return store.APIToken{}, err
	}
	out := store.NewAPITokenRecord(in)
	scopes, agents := store.EncodeTokenLists(out)
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO api_tokens (id, user_id, name, secret_hash, scopes, agent_ids,
			created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			out.ID, out.UserID, out.Name, in.SecretHash, scopes, agents, out.CreatedAt, out.ExpiresAt)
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
	err := x.s.pool.QueryRow(ctx, `SELECT `+tokenColumns+`, t.secret_hash, `+userColumns+`
		FROM api_tokens t JOIN users u ON u.id = t.user_id WHERE t.id = $1`, id).
		Scan(append(append(tr.dest(), &hash), ur.dest()...)...)
	if err != nil {
		return store.APIToken{}, "", store.User{}, mapErr(err)
	}
	t, err := tr.token()
	if err != nil {
		return store.APIToken{}, "", store.User{}, err
	}
	return t, hash, ur.user(), nil
}

func (x apiTokens) List(ctx context.Context, userID string, now time.Time) ([]store.APIToken, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT `+tokenColumns+` FROM api_tokens t
		WHERE t.user_id = $1 AND t.revoked_at IS NULL AND t.expires_at > $2
		ORDER BY t.created_at DESC, t.id`, userID, utc(now))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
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
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE api_tokens SET last_used_at = $1
			WHERE id = $2 AND revoked_at IS NULL`, utc(at), id))
	})
}

func (x apiTokens) Revoke(ctx context.Context, userID, id string, at time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = $1
			WHERE id = $2 AND user_id = $3 AND revoked_at IS NULL`, utc(at), id, userID))
	})
}

func (x apiTokens) RevokeUser(ctx context.Context, userID string, at time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = $1
			WHERE user_id = $2 AND revoked_at IS NULL`, utc(at), userID)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

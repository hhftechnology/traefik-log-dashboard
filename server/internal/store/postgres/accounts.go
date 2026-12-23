package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type users struct{ s *Store }

type sessions struct{ s *Store }

// Users returns the local accounts.
func (s *Store) Users() store.Users { return users{s} }

// Sessions returns the sign-in sessions.
func (s *Store) Sessions() store.Sessions { return sessions{s} }

const userColumns = `u.id, u.username, u.display_name, u.role, u.disabled, u.created_at,
	u.updated_at, u.password_changed_at, u.last_sign_in_at,
	EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)`

// userRow holds the raw columns of userColumns.
type userRow struct {
	u          store.User
	lastSignIn *time.Time
}

func (r *userRow) dest() []any {
	return []any{&r.u.ID, &r.u.Username, &r.u.DisplayName, &r.u.Role, &r.u.Disabled, &r.u.CreatedAt,
		&r.u.UpdatedAt, &r.u.PasswordChangedAt, &r.lastSignIn, &r.u.SecondFactor}
}

func (r *userRow) user() store.User {
	u := r.u
	u.CreatedAt, u.UpdatedAt, u.PasswordChangedAt = utc(u.CreatedAt), utc(u.UpdatedAt), utc(u.PasswordChangedAt)
	u.LastSignInAt = utcPtr(r.lastSignIn)
	return u
}

func scanUser(row pgx.Row, extra ...any) (store.User, error) {
	var r userRow
	if err := row.Scan(append(r.dest(), extra...)...); err != nil {
		return store.User{}, err
	}
	return r.user(), nil
}

// lockUser reads one user and locks its row until the transaction ends.
func lockUser(ctx context.Context, tx pgx.Tx, id string) (store.User, error) {
	return scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1 FOR UPDATE`, id))
}

// otherEnabledAdmins locks every enabled administrator's row and counts
// those other than id, so two transactions can't each remove a different
// one of the last two.
func otherEnabledAdmins(ctx context.Context, tx pgx.Tx, id string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE role = 'admin' AND NOT disabled ORDER BY id FOR UPDATE`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	n := 0
	for _, v := range ids {
		if v != id {
			n++
		}
	}
	return n, nil
}

func lastAdmin(id string) error {
	return fmt.Errorf("%w: %s is the last enabled administrator", store.ErrConflict, id)
}

func (x users) List(ctx context.Context, after string, limit int) ([]store.User, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT `+userColumns+` FROM users u
		WHERE u.username COLLATE "C" > $1 ORDER BY u.username COLLATE "C" LIMIT $2`, after, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, u)
	}
	return out, mapErr(rows.Err())
}

func (x users) Get(ctx context.Context, id string) (store.User, error) {
	u, err := scanUser(x.s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1`, id))
	return u, mapErr(err)
}

func (x users) Credential(ctx context.Context, username string) (store.UserCredential, error) {
	return x.credential(ctx, `u.username = $1`, username)
}

func (x users) CredentialByID(ctx context.Context, id string) (store.UserCredential, error) {
	return x.credential(ctx, `u.id = $1`, id)
}

func (x users) credential(ctx context.Context, where, arg string) (store.UserCredential, error) {
	var c store.UserCredential
	var err error
	c.User, err = scanUser(x.s.pool.QueryRow(ctx, `SELECT `+userColumns+`, u.password_hash FROM users u WHERE `+where, arg),
		&c.PasswordHash)
	return c, mapErr(err)
}

func (x users) Create(ctx context.Context, in store.NewUser) (store.User, error) {
	if err := store.ValidateNewUser(in); err != nil {
		return store.User{}, err
	}
	now := utc(x.s.now())
	u := store.User{ID: store.NewID("usr_"), Username: in.Username, DisplayName: in.DisplayName, Role: in.Role,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	// Audit events of this write name the new user.
	store.FillAuditTarget(ctx, u.ID)
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, username, display_name, password_hash, role, disabled,
			created_at, updated_at, password_changed_at) VALUES ($1, $2, $3, $4, $5, FALSE, $6, $6, $6)`,
			u.ID, u.Username, in.DisplayName, in.PasswordHash, u.Role, now)
		return err
	})
	if err != nil {
		return store.User{}, err
	}
	return u, nil
}

// Update locks the user's row, and every enabled administrator's when the
// patch could remove one, so the last-administrator check holds against
// concurrent writers.
func (x users) Update(ctx context.Context, id string, p store.UserPatch) (store.User, error) {
	if err := store.ValidateUserPatch(p); err != nil {
		return store.User{}, err
	}
	now := utc(x.s.now())
	var out store.User
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		cur, err := lockUser(ctx, tx, id)
		if err != nil {
			return err
		}
		ch := store.PlanUserChange(cur, p)
		if ch.LeavesAdmins {
			if n, err := otherEnabledAdmins(ctx, tx, id); err != nil {
				return err
			} else if n == 0 {
				return lastAdmin(id)
			}
		}
		sets := []string{"updated_at = $1"}
		args := []any{now}
		add := func(col string, v any) {
			args = append(args, v)
			sets = append(sets, col+" = $"+strconv.Itoa(len(args)))
		}
		if p.SetDisplayName {
			add("display_name", p.DisplayName)
		}
		if p.Role != nil {
			add("role", *p.Role)
		}
		if p.Disabled != nil && *p.Disabled != cur.Disabled {
			var at *time.Time
			if *p.Disabled {
				at = &now
			}
			add("disabled", *p.Disabled)
			add("disabled_at", at)
		}
		if p.PasswordHash != nil {
			add("password_hash", *p.PasswordHash)
			add("password_changed_at", now)
		}
		args = append(args, id)
		q := `UPDATE users SET ` + strings.Join(sets, ", ") + ` WHERE id = $` + strconv.Itoa(len(args))
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return err
		}
		if ch.RevokeSessions {
			if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = $1
				WHERE user_id = $2 AND revoked_at IS NULL AND id <> $3`, now, id, p.KeepSessionID); err != nil {
				return err
			}
		}
		if ch.RevokeTokens {
			if _, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked_at = $1
				WHERE user_id = $2 AND revoked_at IS NULL`, now, id); err != nil {
				return err
			}
		}
		out, err = scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1`, id))
		return err
	})
	if err != nil {
		return store.User{}, err
	}
	return out, nil
}

// Delete removes the user's selection with it; its sessions go by the
// foreign key's cascade.
func (x users) Delete(ctx context.Context, id string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		cur, err := lockUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.Role == store.RoleAdmin && !cur.Disabled {
			if n, err := otherEnabledAdmins(ctx, tx, id); err != nil {
				return err
			} else if n == 0 {
				return lastAdmin(id)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_selection_sets WHERE user_id = $1`, id); err != nil {
			return err
		}
		return affected(tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, id))
	})
}

func (x users) RecordSignIn(ctx context.Context, id string, at time.Time, rehash string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		if rehash != "" {
			return affected(tx.Exec(ctx, `UPDATE users SET last_sign_in_at = $1, password_hash = $2 WHERE id = $3`,
				utc(at), rehash, id))
		}
		return affected(tx.Exec(ctx, `UPDATE users SET last_sign_in_at = $1 WHERE id = $2`, utc(at), id))
	})
}

const sessionColumns = `s.id, s.user_id, s.kind, s.device_label, s.created_at, s.last_seen_at,
	s.idle_expires_at, s.absolute_expires_at, s.ip_prefix, s.user_agent, s.revoked_at`

// sessionRow holds the raw columns of sessionColumns.
type sessionRow struct {
	s                    store.Session
	label, prefix, agent *string
	revoked              *time.Time
}

func (r *sessionRow) dest() []any {
	return []any{&r.s.ID, &r.s.UserID, &r.s.Kind, &r.label, &r.s.CreatedAt, &r.s.LastSeenAt, &r.s.IdleExpiresAt,
		&r.s.AbsoluteExpiresAt, &r.prefix, &r.agent, &r.revoked}
}

func (r *sessionRow) session() store.Session {
	s := r.s
	s.DeviceLabel, s.IPPrefix, s.UserAgent = deref(r.label), deref(r.prefix), deref(r.agent)
	s.CreatedAt, s.LastSeenAt = utc(s.CreatedAt), utc(s.LastSeenAt)
	s.IdleExpiresAt, s.AbsoluteExpiresAt = utc(s.IdleExpiresAt), utc(s.AbsoluteExpiresAt)
	s.RevokedAt = utcPtr(r.revoked)
	return s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// orNull stores an empty string as NULL.
func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (x sessions) Create(ctx context.Context, in store.NewSession) (store.Session, error) {
	if err := store.ValidateNewSession(in); err != nil {
		return store.Session{}, err
	}
	out := store.NewSessionRecord(in)
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO sessions (id, id_hash, user_id, kind, device_label, created_at,
			last_seen_at, idle_expires_at, absolute_expires_at, ip_prefix, user_agent)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			out.ID, in.IDHash, out.UserID, out.Kind, orNull(out.DeviceLabel), out.CreatedAt, out.LastSeenAt,
			out.IdleExpiresAt, out.AbsoluteExpiresAt, orNull(out.IPPrefix), orNull(out.UserAgent))
		return err
	})
	if err != nil {
		return store.Session{}, err
	}
	return out, nil
}

func (x sessions) Lookup(ctx context.Context, idHash string) (store.Session, store.User, error) {
	var sr sessionRow
	var ur userRow
	err := x.s.pool.QueryRow(ctx, `SELECT `+sessionColumns+`, `+userColumns+`
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = $1`, idHash).Scan(append(sr.dest(), ur.dest()...)...)
	if err != nil {
		return store.Session{}, store.User{}, mapErr(err)
	}
	return sr.session(), ur.user(), nil
}

func (x sessions) Touch(ctx context.Context, id string, lastSeen, idleExpires time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE sessions SET last_seen_at = $1, idle_expires_at = $2
			WHERE id = $3 AND revoked_at IS NULL`, utc(lastSeen), utc(idleExpires), id))
	})
}

func (x sessions) List(ctx context.Context, userID string, now time.Time) ([]store.Session, error) {
	rows, err := x.s.pool.Query(ctx, `SELECT `+sessionColumns+` FROM sessions s
		WHERE s.user_id = $1 AND s.revoked_at IS NULL AND s.idle_expires_at > $2 AND s.absolute_expires_at > $2
		ORDER BY s.created_at DESC, s.id`, userID, utc(now))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Session
	for rows.Next() {
		var r sessionRow
		if err := rows.Scan(r.dest()...); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, r.session())
	}
	return out, mapErr(rows.Err())
}

func (x sessions) Revoke(ctx context.Context, userID, id string, at time.Time) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		return affected(tx.Exec(ctx, `UPDATE sessions SET revoked_at = $1
			WHERE id = $2 AND user_id = $3 AND revoked_at IS NULL`, utc(at), id, userID))
	})
}

func (x sessions) RevokeUser(ctx context.Context, userID, keep string, at time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = $1
			WHERE user_id = $2 AND revoked_at IS NULL AND id <> $3`, utc(at), userID, keep)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

func (x sessions) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM sessions
			WHERE revoked_at < $1 OR idle_expires_at < $1 OR absolute_expires_at < $1`, utc(cutoff))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

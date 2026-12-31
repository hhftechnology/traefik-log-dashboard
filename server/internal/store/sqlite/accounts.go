package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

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
	u                         store.User
	display, lastSignIn       sql.NullString
	created, updated, changed string
}

func (r *userRow) dest() []any {
	return []any{&r.u.ID, &r.u.Username, &r.display, &r.u.Role, &r.u.Disabled, &r.created, &r.updated, &r.changed, &r.lastSignIn, &r.u.SecondFactor}
}

func (r *userRow) user() (store.User, error) {
	u := r.u
	if r.display.Valid {
		u.DisplayName = &r.display.String
	}
	var err error
	if u.CreatedAt, err = parseTime(r.created); err == nil {
		if u.UpdatedAt, err = parseTime(r.updated); err == nil {
			if u.PasswordChangedAt, err = parseTime(r.changed); err == nil {
				u.LastSignInAt, err = parseTimePtr(r.lastSignIn)
			}
		}
	}
	if err != nil {
		return store.User{}, fmt.Errorf("%w: users: %v", store.ErrUnavailable, err)
	}
	return u, nil
}

func scanUser(row scanner, extra ...any) (store.User, error) {
	var r userRow
	if err := row.Scan(append(r.dest(), extra...)...); err != nil {
		return store.User{}, err
	}
	return r.user()
}

func getUserTx(ctx context.Context, tx *sql.Tx, id string) (store.User, error) {
	return scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = ?`, id))
}

// otherEnabledAdmins counts enabled administrators other than id.
func otherEnabledAdmins(ctx context.Context, tx *sql.Tx, id string) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled = 0 AND id <> ?`, id).Scan(&n)
	return n, err
}

func lastAdmin(id string) error {
	return fmt.Errorf("%w: %s is the last enabled administrator", store.ErrConflict, id)
}

func (x users) List(ctx context.Context, after string, limit int) ([]store.User, error) {
	rows, err := x.s.r.QueryContext(ctx, `SELECT `+userColumns+` FROM users u
		WHERE u.username > ? ORDER BY u.username LIMIT ?`, after, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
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
	u, err := scanUser(x.s.r.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = ?`, id))
	return u, mapErr(err)
}

func (x users) Credential(ctx context.Context, username string) (store.UserCredential, error) {
	return x.credential(ctx, `u.username = ?`, username)
}

func (x users) CredentialByID(ctx context.Context, id string) (store.UserCredential, error) {
	return x.credential(ctx, `u.id = ?`, id)
}

func (x users) credential(ctx context.Context, where, arg string) (store.UserCredential, error) {
	var c store.UserCredential
	var err error
	c.User, err = scanUser(x.s.r.QueryRowContext(ctx, `SELECT `+userColumns+`, u.password_hash FROM users u WHERE `+where, arg),
		&c.PasswordHash)
	return c, mapErr(err)
}

func (x users) Create(ctx context.Context, in store.NewUser) (store.User, error) {
	if err := store.ValidateNewUser(in); err != nil {
		return store.User{}, err
	}
	now := x.s.now().Truncate(time.Microsecond)
	u := store.User{ID: store.NewID("usr_"), Username: in.Username, DisplayName: in.DisplayName, Role: in.Role,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	// Audit events of this write name the new user.
	store.FillAuditTarget(ctx, u.ID)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, display_name, password_hash, role, disabled,
			created_at, updated_at, password_changed_at) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			u.ID, u.Username, in.DisplayName, in.PasswordHash, u.Role, fmtTime(now), fmtTime(now), fmtTime(now))
		return err
	})
	if err != nil {
		return store.User{}, err
	}
	return u, nil
}

// Update runs in one write transaction, so the last-administrator check
// and the change it guards can't be split by another writer.
func (x users) Update(ctx context.Context, id string, p store.UserPatch) (store.User, error) {
	if err := store.ValidateUserPatch(p); err != nil {
		return store.User{}, err
	}
	now := x.s.now().Truncate(time.Microsecond)
	var out store.User
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		cur, err := getUserTx(ctx, tx, id)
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
		sets := []string{"updated_at = ?"}
		args := []any{fmtTime(now)}
		if p.SetDisplayName {
			sets, args = append(sets, "display_name = ?"), append(args, p.DisplayName)
		}
		if p.Role != nil {
			sets, args = append(sets, "role = ?"), append(args, *p.Role)
		}
		if p.Disabled != nil && *p.Disabled != cur.Disabled {
			var at any
			if *p.Disabled {
				at = fmtTime(now)
			}
			sets, args = append(sets, "disabled = ?", "disabled_at = ?"), append(args, *p.Disabled, at)
		}
		if p.PasswordHash != nil {
			sets, args = append(sets, "password_hash = ?", "password_changed_at = ?"), append(args, *p.PasswordHash, fmtTime(now))
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id = ?`, append(args, id)...); err != nil {
			return err
		}
		if ch.RevokeSessions {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?
				WHERE user_id = ? AND revoked_at IS NULL AND id <> ?`, fmtTime(now), id, p.KeepSessionID); err != nil {
				return err
			}
		}
		if ch.RevokeTokens {
			if _, err := tx.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ?
				WHERE user_id = ? AND revoked_at IS NULL`, fmtTime(now), id); err != nil {
				return err
			}
		}
		out, err = getUserTx(ctx, tx, id)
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
	return x.s.write(ctx, func(tx *sql.Tx) error {
		cur, err := getUserTx(ctx, tx, id)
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
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_selection_sets WHERE user_id = ?`, id); err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id))
	})
}

func (x users) RecordSignIn(ctx context.Context, id string, at time.Time, rehash string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		if rehash != "" {
			return affected(tx.ExecContext(ctx, `UPDATE users SET last_sign_in_at = ?, password_hash = ? WHERE id = ?`,
				fmtTime(at), rehash, id))
		}
		return affected(tx.ExecContext(ctx, `UPDATE users SET last_sign_in_at = ? WHERE id = ?`, fmtTime(at), id))
	})
}

const sessionColumns = `s.id, s.user_id, s.kind, s.device_label, s.created_at, s.last_seen_at,
	s.idle_expires_at, s.absolute_expires_at, s.ip_prefix, s.user_agent, s.revoked_at`

// sessionRow holds the raw columns of sessionColumns.
type sessionRow struct {
	s                             store.Session
	label, prefix, agent, revoked sql.NullString
	created, seen, idle, absolute string
}

func (r *sessionRow) dest() []any {
	return []any{&r.s.ID, &r.s.UserID, &r.s.Kind, &r.label, &r.created, &r.seen, &r.idle, &r.absolute,
		&r.prefix, &r.agent, &r.revoked}
}

func (r *sessionRow) session() (store.Session, error) {
	s := r.s
	s.DeviceLabel, s.IPPrefix, s.UserAgent = r.label.String, r.prefix.String, r.agent.String
	var err error
	for _, f := range []struct {
		dst *time.Time
		v   string
	}{{&s.CreatedAt, r.created}, {&s.LastSeenAt, r.seen}, {&s.IdleExpiresAt, r.idle}, {&s.AbsoluteExpiresAt, r.absolute}} {
		if *f.dst, err = parseTime(f.v); err != nil {
			return store.Session{}, fmt.Errorf("%w: sessions: %v", store.ErrUnavailable, err)
		}
	}
	if s.RevokedAt, err = parseTimePtr(r.revoked); err != nil {
		return store.Session{}, fmt.Errorf("%w: sessions: %v", store.ErrUnavailable, err)
	}
	return s, nil
}

// orNull stores an empty string as NULL.
func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (x sessions) Create(ctx context.Context, in store.NewSession) (store.Session, error) {
	if err := store.ValidateNewSession(in); err != nil {
		return store.Session{}, err
	}
	out := store.NewSessionRecord(in)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, id_hash, user_id, kind, device_label, created_at,
			last_seen_at, idle_expires_at, absolute_expires_at, ip_prefix, user_agent) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			out.ID, in.IDHash, out.UserID, out.Kind, orNull(out.DeviceLabel), fmtTime(out.CreatedAt), fmtTime(out.LastSeenAt),
			fmtTime(out.IdleExpiresAt), fmtTime(out.AbsoluteExpiresAt), orNull(out.IPPrefix), orNull(out.UserAgent))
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
	err := x.s.r.QueryRowContext(ctx, `SELECT `+sessionColumns+`, `+userColumns+`
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = ?`, idHash).Scan(append(sr.dest(), ur.dest()...)...)
	if err != nil {
		return store.Session{}, store.User{}, mapErr(err)
	}
	sess, err := sr.session()
	if err != nil {
		return store.Session{}, store.User{}, err
	}
	u, err := ur.user()
	return sess, u, err
}

func (x sessions) Touch(ctx context.Context, id string, lastSeen, idleExpires time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ?, idle_expires_at = ?
			WHERE id = ? AND revoked_at IS NULL`, fmtTime(lastSeen), fmtTime(idleExpires), id))
	})
}

func (x sessions) List(ctx context.Context, userID string, now time.Time) ([]store.Session, error) {
	at := fmtTime(now)
	rows, err := x.s.r.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions s
		WHERE s.user_id = ? AND s.revoked_at IS NULL AND s.idle_expires_at > ? AND s.absolute_expires_at > ?
		ORDER BY s.created_at DESC, s.id`, userID, at, at)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
	var out []store.Session
	for rows.Next() {
		var r sessionRow
		if err := rows.Scan(r.dest()...); err != nil {
			return nil, mapErr(err)
		}
		v, err := r.session()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, mapErr(rows.Err())
}

func (x sessions) Revoke(ctx context.Context, userID, id string, at time.Time) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		return affected(tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?
			WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, fmtTime(at), id, userID))
	})
}

func (x sessions) RevokeUser(ctx context.Context, userID, keep string, at time.Time) (int64, error) {
	var n int64
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?
			WHERE user_id = ? AND revoked_at IS NULL AND id <> ?`, fmtTime(at), userID, keep)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

func (x sessions) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	at := fmtTime(cutoff)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM sessions
			WHERE revoked_at < ? OR idle_expires_at < ? OR absolute_expires_at < ?`, at, at, at)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

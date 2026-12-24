package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type setup struct{ s *Store }

func (s *Store) Setup() store.Setup { return setup{s} }

func (x setup) State(ctx context.Context) (store.SetupState, error) {
	var completed, admin sql.NullString
	err := x.s.r.QueryRowContext(ctx, `SELECT completed_at, admin_user_id FROM setup_state WHERE id = 1`).Scan(&completed, &admin)
	if err != nil {
		return store.SetupState{}, mapErr(err)
	}
	var st store.SetupState
	if completed.Valid {
		t, err := parseTime(completed.String)
		if err != nil {
			return store.SetupState{}, fmt.Errorf("%w: setup_state.completed_at: %v", store.ErrUnavailable, err)
		}
		st = store.SetupState{CompletedAt: t, AdminUserID: admin.String}
	}
	return st, nil
}

// Complete runs in one write transaction, which SQLite starts with BEGIN
// IMMEDIATE, so concurrent callers take turns. The update only matches the
// row while completed_at is NULL; when it matches nothing, setup is done
// and the transaction rolls back without the user.
func (x setup) Complete(ctx context.Context, in store.NewAdmin) (store.User, error) {
	if err := store.ValidateNewAdmin(in); err != nil {
		return store.User{}, err
	}
	now := x.s.now().Truncate(time.Microsecond)
	u := store.User{ID: store.NewID("usr_"), Username: in.Username, Role: store.RoleAdmin,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	// Audit events of this write name the new user.
	store.FillAuditTarget(ctx, u.ID)
	err := x.s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, role, disabled, created_at,
			updated_at, password_changed_at) VALUES (?, ?, ?, ?, 0, ?, ?, ?)`,
			u.ID, u.Username, in.PasswordHash, u.Role, fmtTime(now), fmtTime(now), fmtTime(now)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE setup_state SET completed_at = ?, admin_user_id = ?
			WHERE id = 1 AND completed_at IS NULL`, fmtTime(now), u.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return fmt.Errorf("%w: setup already completed", store.ErrConflict)
		}
		return nil
	})
	if err != nil {
		return store.User{}, err
	}
	return u, nil
}

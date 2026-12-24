package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type setup struct{ s *Store }

func (s *Store) Setup() store.Setup { return setup{s} }

func (x setup) State(ctx context.Context) (store.SetupState, error) {
	var completed *time.Time
	var admin *string
	err := x.s.pool.QueryRow(ctx, `SELECT completed_at, admin_user_id FROM setup_state WHERE id = 1`).Scan(&completed, &admin)
	if err != nil {
		return store.SetupState{}, mapErr(err)
	}
	var st store.SetupState
	if completed != nil && admin != nil {
		st = store.SetupState{CompletedAt: utc(*completed), AdminUserID: *admin}
	}
	return st, nil
}

// Complete creates the user and claims the setup row in one transaction.
// The update matches only while completed_at is NULL; a concurrent caller
// waits on the row lock, then finds it set, matches nothing and rolls back
// without its user.
func (x setup) Complete(ctx context.Context, in store.NewAdmin) (store.User, error) {
	if err := store.ValidateNewAdmin(in); err != nil {
		return store.User{}, err
	}
	now := utc(x.s.now())
	u := store.User{ID: store.NewID("usr_"), Username: in.Username, Role: store.RoleAdmin,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now}
	// Audit events of this write name the new user.
	store.FillAuditTarget(ctx, u.ID)
	err := x.s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, username, password_hash, role, disabled, created_at,
			updated_at, password_changed_at) VALUES ($1, $2, $3, $4, FALSE, $5, $5, $5)`,
			u.ID, u.Username, in.PasswordHash, u.Role, now); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE setup_state SET completed_at = $1, admin_user_id = $2
			WHERE id = 1 AND completed_at IS NULL`, now, u.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("%w: setup already completed", store.ErrConflict)
		}
		return nil
	})
	if err != nil {
		return store.User{}, err
	}
	return u, nil
}

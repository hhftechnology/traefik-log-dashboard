package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// allAgents is the agent_grants row that means every agent.
const allAgents = "*"

type access struct{ s *Store }

// Access returns each user's agents and grants.
func (s *Store) Access() store.Access { return access{s} }

func (x access) Get(ctx context.Context, userID string) (store.UserAccess, error) {
	tx, err := x.s.r.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return store.UserAccess{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback() }()
	a, err := readAccess(ctx, tx, userID)
	return a, mapErr(err)
}

func readAccess(ctx context.Context, tx *sql.Tx, userID string) (store.UserAccess, error) {
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, userID).Scan(&one); err != nil {
		return store.UserAccess{}, err
	}
	a := store.UserAccess{AgentIDs: []string{}, Grants: []string{}}
	ids, err := column(ctx, tx, `SELECT agent_id FROM agent_grants WHERE user_id = ? ORDER BY agent_id`, userID)
	if err != nil {
		return store.UserAccess{}, err
	}
	for _, id := range ids {
		if id == allAgents {
			a.AllAgents = true
			continue
		}
		a.AgentIDs = append(a.AgentIDs, id)
	}
	if a.AllAgents {
		a.AgentIDs = []string{}
	}
	if a.Grants, err = column(ctx, tx, `SELECT permission FROM permission_grants WHERE user_id = ? ORDER BY permission`, userID); err != nil {
		return store.UserAccess{}, err
	}
	return a, nil
}

func column(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (x access) Set(ctx context.Context, userID string, a store.UserAccess, grantedBy string, at time.Time) error {
	a, err := store.NormalizeAccess(a)
	if err != nil {
		return err
	}
	var by any
	if grantedBy != "" {
		by = grantedBy
	}
	when := fmtTime(at)
	return x.s.write(ctx, func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, userID).Scan(&one); err != nil {
			return err
		}
		// Rows that stay keep who granted them and when.
		cur, err := readAccess(ctx, tx, userID)
		if err != nil {
			return err
		}
		want := a.AgentIDs
		if a.AllAgents {
			want = []string{allAgents}
		}
		have := cur.AgentIDs
		if cur.AllAgents {
			have = []string{allAgents}
		}
		if err := syncRows(ctx, tx, "agent_grants", "agent_id", userID, have, want, by, when); err != nil {
			return err
		}
		return syncRows(ctx, tx, "permission_grants", "permission", userID, cur.Grants, a.Grants, by, when)
	})
}

// syncRows makes the user's rows of table hold exactly want.
func syncRows(ctx context.Context, tx *sql.Tx, table, col, userID string, have, want []string, by any, at string) error {
	for _, v := range have {
		if !slices.Contains(want, v) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE user_id = ? AND `+col+` = ?`, userID, v); err != nil {
				return err
			}
		}
	}
	for _, v := range want {
		if !slices.Contains(have, v) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (user_id, `+col+`, granted_by, granted_at)
				VALUES (?, ?, ?, ?)`, userID, v, by, at); err != nil {
				return err
			}
		}
	}
	return nil
}

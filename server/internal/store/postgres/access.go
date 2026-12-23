package postgres

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// allAgents is the agent_grants row that means every agent.
const allAgents = "*"

type access struct{ s *Store }

// Access returns each user's agents and grants.
func (s *Store) Access() store.Access { return access{s} }

func (x access) Get(ctx context.Context, userID string) (store.UserAccess, error) {
	tx, err := x.s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return store.UserAccess{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, err := readAccess(ctx, tx, userID, false)
	return a, mapErr(err)
}

func readAccess(ctx context.Context, tx pgx.Tx, userID string, lock bool) (store.UserAccess, error) {
	q := `SELECT 1 FROM users WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var one int
	if err := tx.QueryRow(ctx, q, userID).Scan(&one); err != nil {
		return store.UserAccess{}, err
	}
	a := store.UserAccess{AgentIDs: []string{}, Grants: []string{}}
	ids, err := column(ctx, tx, `SELECT agent_id FROM agent_grants WHERE user_id = $1 ORDER BY agent_id`, userID)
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
	if a.Grants, err = column(ctx, tx, `SELECT permission FROM permission_grants WHERE user_id = $1 ORDER BY permission`, userID); err != nil {
		return store.UserAccess{}, err
	}
	return a, nil
}

func column(ctx context.Context, tx pgx.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if out == nil {
		out = []string{}
	}
	return out, err
}

func (x access) Set(ctx context.Context, userID string, a store.UserAccess, grantedBy string, at time.Time) error {
	a, err := store.NormalizeAccess(a)
	if err != nil {
		return err
	}
	var by *string
	if grantedBy != "" {
		by = &grantedBy
	}
	when := utc(at)
	return x.s.write(ctx, func(tx pgx.Tx) error {
		// Locking the user serializes changes to its access. Rows that stay
		// keep who granted them and when.
		cur, err := readAccess(ctx, tx, userID, true)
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
func syncRows(ctx context.Context, tx pgx.Tx, table, col, userID string, have, want []string, by *string, at time.Time) error {
	for _, v := range have {
		if !slices.Contains(want, v) {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id = $1 AND `+col+` = $2`, userID, v); err != nil {
				return err
			}
		}
	}
	for _, v := range want {
		if !slices.Contains(have, v) {
			if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (user_id, `+col+`, granted_by, granted_at)
				VALUES ($1, $2, $3, $4)`, userID, v, by, at); err != nil {
				return err
			}
		}
	}
	return nil
}

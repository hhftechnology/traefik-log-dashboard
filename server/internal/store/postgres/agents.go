package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type agents struct{ s *Store }

const agentCols = `id, name, url, configured_url, source, location, number, status, description, tags, last_seen, token <> ''`

func scanAgent(row pgx.Row, extra ...any) (store.Agent, error) {
	var a store.Agent
	var tags, source string
	var seen *time.Time
	dest := append([]any{&a.ID, &a.Name, &a.URL, &a.ConfiguredURL, &source, &a.Location, &a.Number,
		&a.Status, &a.Description, &tags, &seen, &a.HasToken}, extra...)
	if err := row.Scan(dest...); err != nil {
		return a, err
	}
	a.Source = store.AgentSource(source)
	if err := json.Unmarshal([]byte(tags), &a.Tags); err != nil {
		return a, fmt.Errorf("agent %s tags: %w", a.ID, err)
	}
	a.LastSeen = utcPtr(seen)
	return a, nil
}

func tagsJSON(tags []string) string {
	if tags == nil {
		tags = []string{}
	}
	b, _ := json.Marshal(tags)
	return string(b)
}

func (g agents) List(ctx context.Context) ([]store.Agent, error) {
	rows, err := g.s.pool.Query(ctx, `SELECT `+agentCols+` FROM agents ORDER BY number`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, a)
	}
	return out, mapErr(rows.Err())
}

func (g agents) Get(ctx context.Context, id string) (store.Agent, error) {
	a, err := scanAgent(g.s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agents WHERE id = $1`, id))
	return a, mapErr(err)
}

func getAgentTx(ctx context.Context, tx pgx.Tx, id string) (store.Agent, string, error) {
	var token string
	a, err := scanAgent(tx.QueryRow(ctx, `SELECT `+agentCols+`, token FROM agents WHERE id = $1`, id), &token)
	return a, token, err
}

// lockAgentTx reads the agent as getAgentTx does and locks its row until
// tx ends. Update reads, patches and writes the whole row, so without the
// lock two patches to different fields could each overwrite the other's
// change; with it they apply one after the other, as on SQLite.
func lockAgentTx(ctx context.Context, tx pgx.Tx, id string) (store.Agent, string, error) {
	var token string
	a, err := scanAgent(tx.QueryRow(ctx, `SELECT `+agentCols+`, token FROM agents WHERE id = $1 FOR UPDATE`, id), &token)
	return a, token, err
}

func (g agents) Create(ctx context.Context, in store.NewAgent) (store.Agent, error) {
	if in.Source == "" {
		in.Source = store.SourceUser
	}
	if in.Location == "" {
		in.Location = "on-site"
	}
	if err := store.ValidateAgent(in.Name, in.URL, in.Location, in.Source); err != nil {
		return store.Agent{}, err
	}
	var out store.Agent
	err := g.s.write(ctx, func(tx pgx.Tx) error {
		// Creates take turns, as SQLite's single writer does, so two of
		// them never draw the same number. Reads go on meanwhile.
		if _, err := tx.Exec(ctx, `LOCK TABLE agents IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		var next int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM agents`).Scan(&next); err != nil {
			return err
		}
		id := in.ID
		if id == "" {
			id = fmt.Sprintf("agent-%03d", next)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO agents
			(id, name, url, configured_url, token, source, location, number, status, description, tags)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'checking', $9, $10)`,
			id, in.Name, in.URL, in.ConfiguredURL, in.Token, string(in.Source), in.Location, next, in.Description, tagsJSON(in.Tags)); err != nil {
			return err
		}
		var err error
		out, _, err = getAgentTx(ctx, tx, id)
		return err
	})
	return out, err
}

func (g agents) Update(ctx context.Context, id string, p store.AgentPatch) (store.Agent, error) {
	var out store.Agent
	err := g.s.write(ctx, func(tx pgx.Tx) error {
		a, token, err := lockAgentTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if a.Source == store.SourceEnv && (p.Name != nil || p.URL != nil || p.ConfiguredURL != nil || p.Token != nil ||
			p.Location != nil || p.Description != nil || p.Tags != nil) {
			return fmt.Errorf("%w: agent %s comes from the environment; only status and last seen change", store.ErrImmutable, id)
		}
		set(&a.Name, p.Name)
		set(&a.URL, p.URL)
		set(&a.ConfiguredURL, p.ConfiguredURL)
		set(&token, p.Token)
		set(&a.Location, p.Location)
		set(&a.Status, p.Status)
		set(&a.Description, p.Description)
		if p.Tags != nil {
			a.Tags = *p.Tags
		}
		if p.LastSeen != nil {
			a.LastSeen = utcPtr(p.LastSeen)
		}
		if err := store.ValidateAgent(a.Name, a.URL, a.Location, a.Source); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agents SET name = $1, url = $2, configured_url = $3, token = $4,
			location = $5, status = $6, description = $7, tags = $8, last_seen = $9 WHERE id = $10`,
			a.Name, a.URL, a.ConfiguredURL, token, a.Location, a.Status, a.Description, tagsJSON(a.Tags),
			a.LastSeen, id); err != nil {
			return err
		}
		out, _, err = getAgentTx(ctx, tx, id)
		return err
	})
	return out, err
}

func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

func (g agents) Delete(ctx context.Context, id string) error {
	return g.s.write(ctx, func(tx pgx.Tx) error {
		var source string
		if err := tx.QueryRow(ctx, `SELECT source FROM agents WHERE id = $1`, id).Scan(&source); err != nil {
			return err
		}
		if store.AgentSource(source) == store.SourceEnv {
			return fmt.Errorf("%w: agent %s comes from the environment", store.ErrImmutable, id)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_grants WHERE agent_id = $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM agents WHERE id = $1`, id)
		return err
	})
}

func (g agents) Credential(ctx context.Context, id string) (string, error) {
	var token string
	err := g.s.pool.QueryRow(ctx, `SELECT token FROM agents WHERE id = $1`, id).Scan(&token)
	return token, mapErr(err)
}

type selection struct{ s *Store }

func (x selection) Get(ctx context.Context, userID string) (string, error) {
	var id string
	err := x.s.pool.QueryRow(ctx, `SELECT agent_id FROM agent_selections WHERE user_id = $1`, userID).Scan(&id)
	return id, mapErr(err)
}

func (x selection) Set(ctx context.Context, userID, agentID string) error {
	if userID == "" {
		return fmt.Errorf("%w: user ID is empty", store.ErrInvalid)
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO agent_selections (user_id, agent_id, updated_at) VALUES ($1, $2, $3)
			ON CONFLICT (user_id) DO UPDATE SET agent_id = excluded.agent_id, updated_at = excluded.updated_at`,
			userID, agentID, x.s.now())
		return err
	})
}

func (x selection) Clear(ctx context.Context, userID string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM agent_selections WHERE user_id = $1`, userID)
		return err
	})
}

type settings struct{ s *Store }

func (x settings) Get(ctx context.Context, key string) ([]byte, error) {
	var v string
	err := x.s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&v)
	if err != nil {
		return nil, mapErr(err)
	}
	return []byte(v), nil
}

func (x settings) Set(ctx context.Context, key string, value []byte) error {
	if err := store.ValidateSetting(key, value); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			key, string(value), x.s.now())
		return err
	})
}

func (x settings) Delete(ctx context.Context, key string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
		return err
	})
}

func (g agents) SyncEnv(ctx context.Context, in []store.EnvAgent) (store.EnvSyncResult, error) {
	want, err := store.NormalizeEnvAgents(in)
	if err != nil {
		return store.EnvSyncResult{}, err
	}
	var res store.EnvSyncResult
	err = g.s.write(ctx, func(tx pgx.Tx) error {
		res = store.EnvSyncResult{}
		// One writer at a time, as for Create, so numbers stay unique.
		if _, err := tx.Exec(ctx, `LOCK TABLE agents IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		stale, err := staleEnvAgents(ctx, tx, want)
		if err != nil {
			return err
		}
		for _, id := range stale {
			var n int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM agent_selections WHERE agent_id = $1`, id).Scan(&n); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM agent_grants WHERE agent_id = $1`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM agents WHERE id = $1 AND source = 'env'`, id); err != nil {
				return err
			}
			res.ClearedSelections += n
			res.Removed = append(res.Removed, id)
		}
		for _, a := range want {
			cur, token, err := getAgentTx(ctx, tx, a.ID)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				var next int64
				if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM agents`).Scan(&next); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO agents
					(id, name, url, configured_url, token, source, location, number, status, description, tags)
					VALUES ($1, $2, $3, $4, $5, 'env', $6, $7, 'checking', $8, $9)`,
					a.ID, a.Name, a.URL, a.URL, a.Token, a.Location, next, a.Description, tagsJSON(a.Tags)); err != nil {
					return err
				}
				res.Added = append(res.Added, a.ID)
			case err != nil:
				return err
			case cur.Source != store.SourceEnv:
				return fmt.Errorf("%w: agent %s was added by a user; the environment cannot take it over", store.ErrConflict, a.ID)
			case store.EnvAgentUnchanged(cur, token, a):
			default:
				if _, err := tx.Exec(ctx, `UPDATE agents SET name = $1, url = $2, configured_url = $3, token = $4,
					location = $5, description = $6, tags = $7 WHERE id = $8`,
					a.Name, a.URL, a.URL, a.Token, a.Location, a.Description, tagsJSON(a.Tags), a.ID); err != nil {
					return err
				}
				res.Updated = append(res.Updated, a.ID)
			}
		}
		return nil
	})
	if err != nil {
		return store.EnvSyncResult{}, err
	}
	return res, nil
}

// staleEnvAgents lists the environment agents want leaves out.
func staleEnvAgents(ctx context.Context, tx pgx.Tx, want []store.EnvAgent) ([]string, error) {
	keep := make(map[string]bool, len(want))
	for _, a := range want {
		keep[a.ID] = true
	}
	rows, err := tx.Query(ctx, `SELECT id FROM agents WHERE source = 'env' ORDER BY number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if !keep[id] {
			stale = append(stale, id)
		}
	}
	return stale, rows.Err()
}

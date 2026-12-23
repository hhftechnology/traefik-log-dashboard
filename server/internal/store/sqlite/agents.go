package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type agents struct{ s *Store }

const agentCols = `id, name, url, configured_url, source, location, number, status, description, tags, last_seen, token <> ''`

type scanner interface{ Scan(dest ...any) error }

func scanAgent(row scanner) (store.Agent, error) {
	var a store.Agent
	var tags string
	var seen sql.NullString
	if err := row.Scan(&a.ID, &a.Name, &a.URL, &a.ConfiguredURL, &a.Source, &a.Location, &a.Number,
		&a.Status, &a.Description, &tags, &seen, &a.HasToken); err != nil {
		return a, err
	}
	if err := json.Unmarshal([]byte(tags), &a.Tags); err != nil {
		return a, fmt.Errorf("agent %s tags: %w", a.ID, err)
	}
	var err error
	a.LastSeen, err = parseTimePtr(seen)
	return a, err
}

func tagsJSON(tags []string) string {
	if tags == nil {
		tags = []string{}
	}
	b, _ := json.Marshal(tags)
	return string(b)
}

func (g agents) List(ctx context.Context) ([]store.Agent, error) {
	rows, err := g.s.r.QueryContext(ctx, `SELECT `+agentCols+` FROM agents ORDER BY number`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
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
	a, err := scanAgent(g.s.r.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
	return a, mapErr(err)
}

func getAgentTx(ctx context.Context, tx *sql.Tx, id string) (store.Agent, string, error) {
	var token string
	row := tx.QueryRowContext(ctx, `SELECT `+agentCols+`, token FROM agents WHERE id = ?`, id)
	var a store.Agent
	var tags string
	var seen sql.NullString
	err := row.Scan(&a.ID, &a.Name, &a.URL, &a.ConfiguredURL, &a.Source, &a.Location, &a.Number,
		&a.Status, &a.Description, &tags, &seen, &a.HasToken, &token)
	if err != nil {
		return a, "", err
	}
	if err := json.Unmarshal([]byte(tags), &a.Tags); err != nil {
		return a, "", err
	}
	a.LastSeen, err = parseTimePtr(seen)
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
	err := g.s.write(ctx, func(tx *sql.Tx) error {
		var next int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM agents`).Scan(&next); err != nil {
			return err
		}
		id := in.ID
		if id == "" {
			id = fmt.Sprintf("agent-%03d", next)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agents
			(id, name, url, configured_url, token, source, location, number, status, description, tags)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'checking', ?, ?)`,
			id, in.Name, in.URL, in.ConfiguredURL, in.Token, in.Source, in.Location, next, in.Description, tagsJSON(in.Tags)); err != nil {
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
	err := g.s.write(ctx, func(tx *sql.Tx) error {
		a, token, err := getAgentTx(ctx, tx, id)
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
			a.LastSeen = p.LastSeen
		}
		if err := store.ValidateAgent(a.Name, a.URL, a.Location, a.Source); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET name = ?, url = ?, configured_url = ?, token = ?,
			location = ?, status = ?, description = ?, tags = ?, last_seen = ? WHERE id = ?`,
			a.Name, a.URL, a.ConfiguredURL, token, a.Location, a.Status, a.Description, tagsJSON(a.Tags),
			fmtTimePtr(a.LastSeen), id); err != nil {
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
	return g.s.write(ctx, func(tx *sql.Tx) error {
		var source store.AgentSource
		if err := tx.QueryRowContext(ctx, `SELECT source FROM agents WHERE id = ?`, id).Scan(&source); err != nil {
			return err
		}
		if source == store.SourceEnv {
			return fmt.Errorf("%w: agent %s comes from the environment", store.ErrImmutable, id)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_grants WHERE agent_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
		return err
	})
}

func (g agents) Credential(ctx context.Context, id string) (string, error) {
	var token string
	err := g.s.r.QueryRowContext(ctx, `SELECT token FROM agents WHERE id = ?`, id).Scan(&token)
	return token, mapErr(err)
}

type selection struct{ s *Store }

func (x selection) Get(ctx context.Context, userID string) (string, error) {
	var id string
	err := x.s.r.QueryRowContext(ctx, `SELECT agent_id FROM agent_selections WHERE user_id = ?`, userID).Scan(&id)
	return id, mapErr(err)
}

func (x selection) Set(ctx context.Context, userID, agentID string) error {
	if userID == "" {
		return fmt.Errorf("%w: user ID is empty", store.ErrInvalid)
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_selections (user_id, agent_id, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET agent_id = excluded.agent_id, updated_at = excluded.updated_at`,
			userID, agentID, fmtTime(x.s.now()))
		return err
	})
}

func (x selection) Clear(ctx context.Context, userID string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM agent_selections WHERE user_id = ?`, userID)
		return err
	})
}

type settings struct{ s *Store }

func (x settings) Get(ctx context.Context, key string) ([]byte, error) {
	var v string
	err := x.s.r.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err != nil {
		return nil, mapErr(err)
	}
	return []byte(v), nil
}

func (x settings) Set(ctx context.Context, key string, value []byte) error {
	if err := store.ValidateSetting(key, value); err != nil {
		return err
	}
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			key, string(value), fmtTime(x.s.now()))
		return err
	})
}

func (x settings) Delete(ctx context.Context, key string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key)
		return err
	})
}

// affected returns ErrNotFound when a statement changed no row.
func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (g agents) SyncEnv(ctx context.Context, in []store.EnvAgent) (store.EnvSyncResult, error) {
	want, err := store.NormalizeEnvAgents(in)
	if err != nil {
		return store.EnvSyncResult{}, err
	}
	var res store.EnvSyncResult
	err = g.s.write(ctx, func(tx *sql.Tx) error {
		res = store.EnvSyncResult{}
		stale, err := staleEnvAgents(ctx, tx, want)
		if err != nil {
			return err
		}
		for _, id := range stale {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_selections WHERE agent_id = ?`, id).Scan(&n); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM agent_grants WHERE agent_id = ?`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM agents WHERE id = ? AND source = 'env'`, id); err != nil {
				return err
			}
			res.ClearedSelections += n
			res.Removed = append(res.Removed, id)
		}
		for _, a := range want {
			cur, token, err := getAgentTx(ctx, tx, a.ID)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				var next int64
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM agents`).Scan(&next); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO agents
					(id, name, url, configured_url, token, source, location, number, status, description, tags)
					VALUES (?, ?, ?, ?, ?, 'env', ?, ?, 'checking', ?, ?)`,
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
				if _, err := tx.ExecContext(ctx, `UPDATE agents SET name = ?, url = ?, configured_url = ?, token = ?,
					location = ?, description = ?, tags = ? WHERE id = ?`,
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
func staleEnvAgents(ctx context.Context, tx *sql.Tx, want []store.EnvAgent) ([]string, error) {
	keep := make(map[string]bool, len(want))
	for _, a := range want {
		keep[a.ID] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM agents WHERE source = 'env' ORDER BY number`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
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

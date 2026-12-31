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

const agentCols = `id, name, url, configured_url, source, location, number, status, description, tags, last_seen, token <> '', enabled, created_at, updated_at`

func scanAgent(row pgx.Row, extra ...any) (store.Agent, error) {
	var a store.Agent
	var tags, source string
	var seen *time.Time
	dest := append([]any{&a.ID, &a.Name, &a.URL, &a.ConfiguredURL, &source, &a.Location, &a.Number,
		&a.Status, &a.Description, &tags, &seen, &a.HasToken, &a.Enabled, &a.CreatedAt, &a.UpdatedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		return a, err
	}
	a.Source = store.AgentSource(source)
	if err := json.Unmarshal([]byte(tags), &a.Tags); err != nil {
		return a, fmt.Errorf("agent %s tags: %w", a.ID, err)
	}
	a.LastSeen = utcPtr(seen)
	a.CreatedAt = utc(a.CreatedAt)
	a.UpdatedAt = utc(a.UpdatedAt)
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

// urlTakenTx returns the ID of an agent other than except whose URL is the
// same as url, or "".
func urlTakenTx(ctx context.Context, tx pgx.Tx, url, except string) (string, error) {
	rows, err := tx.Query(ctx, `SELECT id, url FROM agents ORDER BY number`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id, u string
		if err := rows.Scan(&id, &u); err != nil {
			return "", err
		}
		if id != except && store.SameAgentURL(u, url) {
			return id, nil
		}
	}
	return "", rows.Err()
}

// insertAgentTx adds a user or environment agent with the next number and
// returns its ID. The caller holds the agents table lock.
func (g agents) insertAgentTx(ctx context.Context, tx pgx.Tx, in store.NewAgent) (string, error) {
	var next int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM agents`).Scan(&next); err != nil {
		return "", err
	}
	id := in.ID
	if id == "" {
		id = fmt.Sprintf("agent-%03d", next)
	}
	now := utc(g.s.now())
	if _, err := tx.Exec(ctx, `INSERT INTO agents
		(id, name, url, configured_url, token, source, location, number, status, description, tags, enabled, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'checking', $9, $10, $11, $12, $12)`,
		id, in.Name, in.URL, in.ConfiguredURL, in.Token, string(in.Source), in.Location, next, in.Description, tagsJSON(in.Tags),
		!in.Disabled, now); err != nil {
		return "", err
	}
	return id, nil
}

// lockAgents makes writers that add agents or compare URLs take turns, as
// SQLite's single writer does, so two of them never draw the same number
// or register the same URL. Reads go on meanwhile.
func lockAgents(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE agents IN EXCLUSIVE MODE`)
	return err
}

func (g agents) Create(ctx context.Context, in store.NewAgent) (store.Agent, error) {
	in, err := store.NormalizeNewAgent(in)
	if err != nil {
		return store.Agent{}, err
	}
	var out store.Agent
	err = g.s.write(ctx, func(tx pgx.Tx) error {
		if err := lockAgents(ctx, tx); err != nil {
			return err
		}
		if in.UniqueURL {
			taken, err := urlTakenTx(ctx, tx, in.URL, "")
			if err != nil {
				return err
			}
			if taken != "" {
				return fmt.Errorf("%w: agent %s has this URL", store.ErrConflict, taken)
			}
		}
		id, err := g.insertAgentTx(ctx, tx, in)
		if err != nil {
			return err
		}
		out, _, err = getAgentTx(ctx, tx, id)
		return err
	})
	return out, err
}

func (g agents) Update(ctx context.Context, id string, p store.AgentPatch) (store.Agent, error) {
	var out store.Agent
	err := g.s.write(ctx, func(tx pgx.Tx) error {
		if p.UniqueURL && p.URL != nil {
			if err := lockAgents(ctx, tx); err != nil {
				return err
			}
		}
		a, token, err := lockAgentTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if a.Source == store.SourceEnv && p.ChangesRegistration() {
			return fmt.Errorf("%w: agent %s comes from the environment; only status and last seen change", store.ErrImmutable, id)
		}
		if p.UniqueURL && p.URL != nil {
			taken, err := urlTakenTx(ctx, tx, *p.URL, id)
			if err != nil {
				return err
			}
			if taken != "" {
				return fmt.Errorf("%w: agent %s has this URL", store.ErrConflict, taken)
			}
		}
		set(&a.Name, p.Name)
		set(&a.URL, p.URL)
		set(&a.ConfiguredURL, p.ConfiguredURL)
		set(&token, p.Token)
		set(&a.Location, p.Location)
		set(&a.Status, p.Status)
		set(&a.Description, p.Description)
		set(&a.Enabled, p.Enabled)
		if p.Tags != nil {
			a.Tags = *p.Tags
		}
		if p.LastSeen != nil {
			a.LastSeen = utcPtr(p.LastSeen)
		}
		if err := store.ValidateAgent(a.Name, a.URL, a.Location, a.Source); err != nil {
			return err
		}
		if p.ChangesRegistration() {
			a.UpdatedAt = utc(g.s.now())
		}
		if _, err := tx.Exec(ctx, `UPDATE agents SET name = $1, url = $2, configured_url = $3, token = $4,
			location = $5, status = $6, description = $7, tags = $8, last_seen = $9, enabled = $10, updated_at = $11 WHERE id = $12`,
			a.Name, a.URL, a.ConfiguredURL, token, a.Location, a.Status, a.Description, tagsJSON(a.Tags),
			a.LastSeen, a.Enabled, a.UpdatedAt, id); err != nil {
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
	return g.s.write(ctx, func(tx pgx.Tx) error { return deleteUserAgentTx(ctx, tx, id) })
}

// deleteUserAgentTx removes a user agent with its selections and grants.
func deleteUserAgentTx(ctx context.Context, tx pgx.Tx, id string) error {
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
}

func (g agents) Credential(ctx context.Context, id string) (string, error) {
	var token string
	err := g.s.pool.QueryRow(ctx, `SELECT token FROM agents WHERE id = $1`, id).Scan(&token)
	return token, mapErr(err)
}

type selection struct{ s *Store }

func (x selection) Get(ctx context.Context, userID string) (store.AgentSelection, error) {
	var out store.AgentSelection
	if err := x.s.pool.QueryRow(ctx, `SELECT updated_at FROM agent_selection_sets WHERE user_id = $1`, userID).Scan(&out.UpdatedAt); err != nil {
		return out, mapErr(err)
	}
	out.UpdatedAt = utc(out.UpdatedAt)
	rows, err := x.s.pool.Query(ctx, `SELECT agent_id FROM agent_selection_items WHERE user_id = $1 ORDER BY position`, userID)
	if err != nil {
		return out, mapErr(err)
	}
	defer rows.Close()
	out.AgentIDs = []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return out, mapErr(err)
		}
		out.AgentIDs = append(out.AgentIDs, id)
	}
	return out, mapErr(rows.Err())
}

func (x selection) Set(ctx context.Context, userID string, agentIDs []string) (store.AgentSelection, error) {
	ids, err := store.NormalizeSelection(userID, agentIDs)
	if err != nil {
		return store.AgentSelection{}, err
	}
	now := utc(x.s.now())
	err = x.s.write(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO agent_selection_sets (user_id, updated_at) VALUES ($1, $2)
			ON CONFLICT (user_id) DO UPDATE SET updated_at = excluded.updated_at`, userID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_selection_items WHERE user_id = $1`, userID); err != nil {
			return err
		}
		for i, id := range ids {
			if _, err := tx.Exec(ctx, `INSERT INTO agent_selection_items (user_id, agent_id, position) VALUES ($1, $2, $3)`,
				userID, id, i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return store.AgentSelection{}, err
	}
	return store.AgentSelection{AgentIDs: ids, UpdatedAt: now}, nil
}

func (x selection) Clear(ctx context.Context, userID string) error {
	return x.s.write(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM agent_selection_sets WHERE user_id = $1`, userID)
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
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM agent_selection_items WHERE agent_id = $1`, id).Scan(&n); err != nil {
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
				if _, err := g.insertAgentTx(ctx, tx, store.NewAgent{ID: a.ID, Name: a.Name, URL: a.URL, ConfiguredURL: a.URL,
					Token: a.Token, Source: store.SourceEnv, Location: a.Location, Description: a.Description, Tags: a.Tags}); err != nil {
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
					location = $5, description = $6, tags = $7, enabled = TRUE, updated_at = $8 WHERE id = $9`,
					a.Name, a.URL, a.URL, a.Token, a.Location, a.Description, tagsJSON(a.Tags), utc(g.s.now()), a.ID); err != nil {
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

func (g agents) Bulk(ctx context.Context, action store.BulkAction, ids []string) ([]store.BulkOutcome, error) {
	if err := store.ValidateBulk(action, ids); err != nil {
		return nil, err
	}
	var out []store.BulkOutcome
	err := g.s.write(ctx, func(tx pgx.Tx) error {
		out = make([]store.BulkOutcome, len(ids))
		for i, id := range ids {
			out[i] = store.BulkOutcome{ID: id}
			a, _, err := lockAgentTx(ctx, tx, id)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				out[i].Err = fmt.Errorf("%w: agent %s", store.ErrNotFound, id)
				continue
			case err != nil:
				return err
			case a.Source == store.SourceEnv:
				out[i].Err = fmt.Errorf("%w: agent %s comes from the environment", store.ErrImmutable, id)
				continue
			}
			switch action {
			case store.BulkDelete:
				err = deleteUserAgentTx(ctx, tx, id)
			default:
				enabled := action == store.BulkEnable
				if a.Enabled != enabled {
					_, err = tx.Exec(ctx, `UPDATE agents SET enabled = $1, updated_at = $2 WHERE id = $3`,
						enabled, utc(g.s.now()), id)
				}
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// errDryRun rolls back a dry-run import after its outcomes are known.
var errDryRun = errors.New("dry run")

func (g agents) Import(ctx context.Context, in []store.NewAgent, o store.ImportOptions) ([]store.ImportOutcome, error) {
	var out []store.ImportOutcome
	rolledBack := false
	err := g.s.write(ctx, func(tx pgx.Tx) error {
		rolledBack = false
		out = make([]store.ImportOutcome, len(in))
		// Agents an earlier entry created or replaced: a later entry with
		// the same URL repeats it and is always a conflict.
		touched := map[string]bool{}
		if err := lockAgents(ctx, tx); err != nil {
			return err
		}
		for i, entry := range in {
			out[i] = store.ImportOutcome{Index: i}
			e, err := store.NormalizeImportEntry(entry)
			if err != nil {
				out[i].Err = err
				continue
			}
			taken, err := urlTakenTx(ctx, tx, e.URL, "")
			if err != nil {
				return err
			}
			if taken == "" {
				id, err := g.insertAgentTx(ctx, tx, e)
				if err != nil {
					return err
				}
				out[i].ID = id
				touched[id] = true
				continue
			}
			out[i].ID = taken
			if touched[taken] {
				out[i].Err = fmt.Errorf("%w: an earlier entry has this URL (agent %s)", store.ErrConflict, taken)
				continue
			}
			cur, token, err := getAgentTx(ctx, tx, taken)
			if err != nil {
				return err
			}
			switch {
			case cur.Source == store.SourceEnv:
				out[i].Err = fmt.Errorf("%w: agent %s with this URL comes from the environment", store.ErrImmutable, taken)
				continue
			case !o.Replace:
				out[i].Err = fmt.Errorf("%w: agent %s has this URL", store.ErrConflict, taken)
				continue
			}
			if e.Token != "" {
				token = e.Token
			}
			if _, err := tx.Exec(ctx, `UPDATE agents SET name = $1, token = $2, description = $3, enabled = $4, updated_at = $5
				WHERE id = $6`, e.Name, token, e.Description, !e.Disabled, utc(g.s.now()), taken); err != nil {
				return err
			}
			out[i].Replaced = true
			touched[taken] = true
		}
		if o.DryRun {
			rolledBack = true
			return errDryRun
		}
		return nil
	})
	if err != nil && !rolledBack {
		return nil, err
	}
	return out, nil
}

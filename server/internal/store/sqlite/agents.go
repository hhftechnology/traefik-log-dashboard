package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

type agents struct{ s *Store }

const agentCols = `id, name, url, configured_url, source, location, number, status, description, tags, last_seen, token <> '', enabled, created_at, updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanAgent(row scanner, extra ...any) (store.Agent, error) {
	var a store.Agent
	var tags, created, updated string
	var seen sql.NullString
	dest := append([]any{&a.ID, &a.Name, &a.URL, &a.ConfiguredURL, &a.Source, &a.Location, &a.Number,
		&a.Status, &a.Description, &tags, &seen, &a.HasToken, &a.Enabled, &created, &updated}, extra...)
	if err := row.Scan(dest...); err != nil {
		return a, err
	}
	if err := json.Unmarshal([]byte(tags), &a.Tags); err != nil {
		return a, fmt.Errorf("agent %s tags: %w", a.ID, err)
	}
	var err error
	if a.LastSeen, err = parseTimePtr(seen); err != nil {
		return a, err
	}
	if a.CreatedAt, err = parseTime(created); err != nil {
		return a, err
	}
	a.UpdatedAt, err = parseTime(updated)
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
	a, err := scanAgent(tx.QueryRowContext(ctx, `SELECT `+agentCols+`, token FROM agents WHERE id = ?`, id), &token)
	return a, token, err
}

// urlTakenTx returns the ID of an agent other than except whose URL is the
// same as url, or "".
func urlTakenTx(ctx context.Context, tx *sql.Tx, url, except string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, url FROM agents ORDER BY number`)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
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
// returns its ID.
func (g agents) insertAgentTx(ctx context.Context, tx *sql.Tx, in store.NewAgent) (string, error) {
	var next int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM agents`).Scan(&next); err != nil {
		return "", err
	}
	id := in.ID
	if id == "" {
		id = fmt.Sprintf("agent-%03d", next)
	}
	now := fmtTime(g.s.now())
	if _, err := tx.ExecContext(ctx, `INSERT INTO agents
		(id, name, url, configured_url, token, source, location, number, status, description, tags, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'checking', ?, ?, ?, ?, ?)`,
		id, in.Name, in.URL, in.ConfiguredURL, in.Token, in.Source, in.Location, next, in.Description, tagsJSON(in.Tags),
		!in.Disabled, now, now); err != nil {
		return "", err
	}
	return id, nil
}

func (g agents) Create(ctx context.Context, in store.NewAgent) (store.Agent, error) {
	in, err := store.NormalizeNewAgent(in)
	if err != nil {
		return store.Agent{}, err
	}
	var out store.Agent
	err = g.s.write(ctx, func(tx *sql.Tx) error {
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
	err := g.s.write(ctx, func(tx *sql.Tx) error {
		a, token, err := getAgentTx(ctx, tx, id)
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
			a.LastSeen = p.LastSeen
		}
		if err := store.ValidateAgent(a.Name, a.URL, a.Location, a.Source); err != nil {
			return err
		}
		if p.ChangesRegistration() {
			a.UpdatedAt = g.s.now()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET name = ?, url = ?, configured_url = ?, token = ?,
			location = ?, status = ?, description = ?, tags = ?, last_seen = ?, enabled = ?, updated_at = ? WHERE id = ?`,
			a.Name, a.URL, a.ConfiguredURL, token, a.Location, a.Status, a.Description, tagsJSON(a.Tags),
			fmtTimePtr(a.LastSeen), a.Enabled, fmtTime(a.UpdatedAt), id); err != nil {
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
	return g.s.write(ctx, func(tx *sql.Tx) error { return deleteUserAgentTx(ctx, tx, id) })
}

// deleteUserAgentTx removes a user agent with its selections and grants.
func deleteUserAgentTx(ctx context.Context, tx *sql.Tx, id string) error {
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
}

func (g agents) Credential(ctx context.Context, id string) (string, error) {
	var token string
	err := g.s.r.QueryRowContext(ctx, `SELECT token FROM agents WHERE id = ?`, id).Scan(&token)
	return token, mapErr(err)
}

type selection struct{ s *Store }

func (x selection) Get(ctx context.Context, userID string) (store.AgentSelection, error) {
	var out store.AgentSelection
	var updated string
	if err := x.s.r.QueryRowContext(ctx, `SELECT updated_at FROM agent_selection_sets WHERE user_id = ?`, userID).Scan(&updated); err != nil {
		return out, mapErr(err)
	}
	var err error
	if out.UpdatedAt, err = parseTime(updated); err != nil {
		return out, mapErr(err)
	}
	rows, err := x.s.r.QueryContext(ctx, `SELECT agent_id FROM agent_selection_items WHERE user_id = ? ORDER BY position`, userID)
	if err != nil {
		return out, mapErr(err)
	}
	defer func() { _ = rows.Close() }()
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
	now := x.s.now()
	err = x.s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_selection_sets (user_id, updated_at) VALUES (?, ?)
			ON CONFLICT (user_id) DO UPDATE SET updated_at = excluded.updated_at`, userID, fmtTime(now)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_selection_items WHERE user_id = ?`, userID); err != nil {
			return err
		}
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO agent_selection_items (user_id, agent_id, position) VALUES (?, ?, ?)`,
				userID, id, i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return store.AgentSelection{}, err
	}
	return store.AgentSelection{AgentIDs: ids, UpdatedAt: now.UTC().Truncate(time.Microsecond)}, nil
}

func (x selection) Clear(ctx context.Context, userID string) error {
	return x.s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM agent_selection_sets WHERE user_id = ?`, userID)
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
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_selection_items WHERE agent_id = ?`, id).Scan(&n); err != nil {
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
				if _, err := tx.ExecContext(ctx, `UPDATE agents SET name = ?, url = ?, configured_url = ?, token = ?,
					location = ?, description = ?, tags = ?, enabled = 1, updated_at = ? WHERE id = ?`,
					a.Name, a.URL, a.URL, a.Token, a.Location, a.Description, tagsJSON(a.Tags), fmtTime(g.s.now()), a.ID); err != nil {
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

func (g agents) Bulk(ctx context.Context, action store.BulkAction, ids []string) ([]store.BulkOutcome, error) {
	if err := store.ValidateBulk(action, ids); err != nil {
		return nil, err
	}
	var out []store.BulkOutcome
	err := g.s.write(ctx, func(tx *sql.Tx) error {
		out = make([]store.BulkOutcome, len(ids))
		for i, id := range ids {
			out[i] = store.BulkOutcome{ID: id}
			a, _, err := getAgentTx(ctx, tx, id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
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
					_, err = tx.ExecContext(ctx, `UPDATE agents SET enabled = ?, updated_at = ? WHERE id = ?`,
						enabled, fmtTime(g.s.now()), id)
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
	err := g.s.write(ctx, func(tx *sql.Tx) error {
		rolledBack = false
		out = make([]store.ImportOutcome, len(in))
		// Agents an earlier entry created or replaced: a later entry with
		// the same URL repeats it and is always a conflict.
		touched := map[string]bool{}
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
			if _, err := tx.ExecContext(ctx, `UPDATE agents SET name = ?, token = ?, description = ?, enabled = ?, updated_at = ?
				WHERE id = ?`, e.Name, token, e.Description, !e.Disabled, fmtTime(g.s.now()), taken); err != nil {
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

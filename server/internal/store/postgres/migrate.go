package postgres

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Each file mirrors the SQLite migration with the same number, so both
// engines are always at the same schema version.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// migrationSource is where migrations are read from. Only tests change
// it, to stop a migration part way.
var migrationSource fs.FS = migrationFS

type migration struct {
	version int
	name    string
	sql     string
}

// migrations returns the embedded migrations in order. Files are named
// NNNN_name.sql with no gaps from 0001.
func migrations() ([]migration, error) {
	names, err := fs.Glob(migrationSource, "migrations/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []migration
	for i, n := range names {
		base := strings.TrimSuffix(strings.TrimPrefix(n, "migrations/"), ".sql")
		v, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil || v != i+1 {
			return nil, fmt.Errorf("migration %s is out of sequence", n)
		}
		body, err := fs.ReadFile(migrationSource, n)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: base, sql: string(body)})
	}
	return out, nil
}

// migrate applies pending migrations forward only, one transaction each,
// on conn, which holds the schema's advisory lock. Migration 1 also
// records the install ID.
func (s *Store) migrate(ctx context.Context, conn *pgxpool.Conn, installID string) error {
	ms, err := migrations()
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	}
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, s.schema).Scan(&exists); err != nil {
		return mapErr(err)
	}
	if !exists {
		if _, err := conn.Exec(ctx, `CREATE SCHEMA `+pgx.Identifier{s.schema}.Sanitize()); err != nil {
			return fmt.Errorf("%w: create schema %s: %s", store.ErrUnavailable, s.schema, describe(err))
		}
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL)`); err != nil {
		return mapErr(err)
	}
	for {
		done := false
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			var cur int
			if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&cur); err != nil {
				return err
			}
			if cur > len(ms) {
				return fmt.Errorf("%w: database is at version %d, this release knows %d", store.ErrSchemaTooNew, cur, len(ms))
			}
			if cur == len(ms) {
				done = true
				return nil
			}
			m := ms[cur]
			if _, err := tx.Exec(ctx, m.sql); err != nil {
				return fmt.Errorf("migration %s: %w", m.name, err)
			}
			now := s.now()
			if m.version == 1 {
				if _, err := tx.Exec(ctx, `INSERT INTO store_identity (id, install_id, created_at) VALUES (1, $1, $2)`, installID, now); err != nil {
					return err
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES ($1, $2, $3)`, m.version, m.name, now)
			return err
		})
		if err != nil {
			return mapErr(err)
		}
		if done {
			return nil
		}
	}
}

// KnownVersion is the newest schema version this release migrates to.
// Backup and restore compare a backup's version with it.
func KnownVersion() (int, error) {
	ms, err := migrations()
	if err != nil {
		return 0, err
	}
	return len(ms), nil
}

// Identity returns the install ID the database records and its applied
// schema version, for the backup sidecar.
func (s *Store) Identity(ctx context.Context) (installID string, version int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT (SELECT install_id FROM store_identity WHERE id = 1),
		(SELECT COALESCE(MAX(version), 0) FROM schema_migrations)`).Scan(&installID, &version)
	if err != nil {
		return "", 0, mapErr(err)
	}
	return installID, version, nil
}

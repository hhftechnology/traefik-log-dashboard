package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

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

// migrate applies pending migrations forward only, one transaction each.
// Each transaction starts with BEGIN IMMEDIATE, so two starts on the same
// file take turns, and re-reads the applied version inside the lock.
// Migration 1 also records the install ID.
func (s *Store) migrate(ctx context.Context, installID string) error {
	ms, err := migrations()
	if err != nil {
		return fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	}
	if _, err := s.w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return mapErr(err)
	}
	for {
		done := false
		err := s.write(ctx, func(tx *sql.Tx) error {
			var cur int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&cur); err != nil {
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
			if _, err := tx.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("migration %s: %w", m.name, err)
			}
			now := fmtTime(s.now())
			if m.version == 1 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO store_identity (id, install_id, created_at) VALUES (1, ?, ?)`, installID, now); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`, m.version, m.name, now)
			return err
		})
		if err != nil || done {
			return err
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

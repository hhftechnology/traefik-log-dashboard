package sqlite_test

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/backup"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// priorRelease is the release's migrations without the newest one: what
// the previous application shipped.
func priorRelease(t *testing.T) (fs.FS, int) {
	t.Helper()
	names, err := fs.Glob(sqlite.Migrations, "migrations/*.sql")
	if err != nil || len(names) < 2 {
		t.Fatalf("migrations: %v %v", names, err)
	}
	prior := fstest.MapFS{}
	for _, n := range names[:len(names)-1] {
		data, err := fs.ReadFile(sqlite.Migrations, n)
		if err != nil {
			t.Fatal(err)
		}
		prior[n] = &fstest.MapFile{Data: data}
	}
	return prior, len(names) - 1
}

// TestRestoreOlderSchemaMigratesForward restores a backup made by the
// previous release (one migration behind) into this release's state
// directory. The restore keeps it as it is; the next open migrates it
// forward and the data and every newer part of the contract work.
func TestRestoreOlderSchemaMigratesForward(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	st, err := statedir.Open(ctx, statedir.Options{Dir: filepath.Join(data, "v4", "dashboard"), LegacyRoot: data})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "prior.db")
	var agentID string
	t.Run("prior release", func(t *testing.T) {
		prior, version := priorRelease(t)
		sqlite.SetMigrationSource(t, prior)
		s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
		if err != nil {
			t.Fatal(err)
		}
		// Written with the prior release's columns: this release's store
		// code may already need columns a newer migration adds.
		db := raw(t, st.Dir)
		agentID = "agent-001"
		if _, err := db.ExecContext(ctx, `INSERT INTO agents (id, name, url, source, location, number, created_at, updated_at)
			VALUES (?, 'edge', 'http://edge:5000', 'user', 'on-site', 1,
			'2026-01-02T03:04:05.000000Z', '2026-01-02T03:04:05.000000Z')`, agentID); err != nil {
			t.Fatal(err)
		}
		// From schema 12 on, a registration keeps its times; the store
		// itself would have written them.
		var dated int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name = 'created_at'`).Scan(&dated); err != nil {
			t.Fatal(err)
		}
		if dated > 0 {
			if _, err := db.ExecContext(ctx, `UPDATE agents SET created_at = '2026-12-23T00:00:00.000000Z',
				updated_at = '2026-12-23T00:00:00.000000Z' WHERE id = ?`, agentID); err != nil {
				t.Fatal(err)
			}
		}
		_ = db.Close()
		h, err := backup.SQLite(ctx, st.Dir, out, nil)
		if err != nil {
			t.Fatal(err)
		}
		if h.SchemaVersion != version {
			t.Fatalf("backup at version %d, want %d", h.SchemaVersion, version)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	})
	if t.Failed() {
		return
	}

	// This release: the database moved on, then the prior backup comes back.
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "later", URL: "http://later:5000"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.RestoreSQLite(ctx, backup.RestoreOptions{State: st, In: out}); err != nil {
		t.Fatalf("restore of the prior release's backup: %v", err)
	}
	s, err = sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatalf("open after restore: %v", err)
	}
	defer func() { _ = s.Close() }()
	agents, err := s.Agents().List(ctx)
	if err != nil || len(agents) != 1 || agents[0].ID != agentID {
		t.Fatalf("agents after restore = %+v, %v", agents, err)
	}
	known, _ := sqlite.KnownVersion()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(st.Dir, sqlite.FileName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if v := version(t, db); v != known {
		t.Fatalf("schema after open = %d, want %d", v, known)
	}
	if _, err := s.Setup().Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "$argon2id$synthetic"}); err != nil {
		t.Fatalf("newer contract part after migrating forward: %v", err)
	}
}

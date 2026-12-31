package postgres_test

// Fault tests for the PostgreSQL engine: interrupted migrations, lock
// contention and a full disk. The full-disk test starts its own disposable
// server whose tablespace is a small tmpfs.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

// lockClass is the store's advisory lock class ("TLD4").
const lockClass int32 = 0x544c4434

// rawConn connects to dsn with schema first on the search path.
func rawConn(t *testing.T, dsn, schema string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func schemaVersion(t *testing.T, c *pgx.Conn, schema string) int {
	t.Helper()
	ctx := context.Background()
	var exists bool
	if err := c.QueryRow(ctx, `SELECT to_regclass(format('%I.schema_migrations', $1::text)) IS NOT NULL`, schema).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		return 0
	}
	var v int
	if err := c.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM `+pgx.Identifier{schema, "schema_migrations"}.Sanitize()).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// relations returns which of names exist as tables or indexes in schema.
func relations(t *testing.T, c *pgx.Conn, schema string, names []string) []string {
	t.Helper()
	var out []string
	for _, n := range names {
		var exists bool
		if err := c.QueryRow(context.Background(), `SELECT to_regclass(format('%I.%I', $1::text, $2::text)) IS NOT NULL`, schema, n).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			out = append(out, n)
		}
	}
	return out
}

// TestInterruptedMigrationRecovers stops each migration after each of its
// statements, and kills the server process of a session in the middle of
// migration 1 while it holds the schema's advisory lock. The next start
// completes the schema; a failed start never leaves part of a migration
// applied.
func TestInterruptedMigrationRecovers(t *testing.T) {
	ctx := context.Background()
	src := postgres.Migrations
	dsn := pgtest.DSN(t)
	names, err := fs.Glob(src, "migrations/*.sql")
	n := len(names)
	if err != nil || n == 0 {
		t.Fatalf("migrations: %v %v", names, err)
	}
	for v := 1; v <= n; v++ {
		sts := storetest.MigrationStatements(t, src, v)
		for k := range len(sts) + 1 {
			t.Run(fmt.Sprintf("Migration%dAfterStatement%d", v, k), func(t *testing.T) {
				o := options(t, t.TempDir(), pgtest.Schema(t))
				postgres.SetMigrationSource(t, storetest.CutMigrations(t, src, v, k))
				s, err := postgres.Open(ctx, o)
				if s != nil || !errors.Is(err, store.ErrUnavailable) {
					t.Fatalf("open with a failing migration = %v, %v", s, err)
				}
				c := rawConn(t, dsn, o.Schema)
				if got := schemaVersion(t, c, o.Schema); got != v-1 {
					t.Fatalf("schema version after failure = %d, want %d", got, v-1)
				}
				if left := relations(t, c, o.Schema, storetest.CreatedNames(sts)); len(left) > 0 {
					t.Fatalf("migration %d half applied: %v exist", v, left)
				}
				postgres.SetMigrationSource(t, src)
				s = mustOpen(t, o)
				defer func() { _ = s.Close() }()
				if got := schemaVersion(t, c, o.Schema); got != n {
					t.Fatalf("schema version after recovery = %d, want %d", got, n)
				}
				if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "ok", URL: "http://ok"}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
	t.Run("SessionKilledMidMigration", func(t *testing.T) {
		o := options(t, t.TempDir(), pgtest.Schema(t))
		c := rawConn(t, dsn, o.Schema)
		if _, err := c.Exec(ctx, `CREATE SCHEMA `+pgx.Identifier{o.Schema}.Sanitize()); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Exec(ctx, `SELECT pg_advisory_lock($1, hashtext($2))`, lockClass, o.Schema); err != nil {
			t.Fatal(err)
		}
		tx, err := c.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL)`); err != nil {
			t.Fatal(err)
		}
		sts := storetest.MigrationStatements(t, src, 1)
		for _, st := range sts[:len(sts)/2] {
			if _, err := tx.Exec(ctx, st); err != nil {
				t.Fatal(err)
			}
		}
		var pid int
		if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		killer := rawConn(t, dsn, "public")
		var killed bool
		if err := killer.QueryRow(ctx, `SELECT pg_terminate_backend($1, 10000)`, pid).Scan(&killed); err != nil || !killed {
			t.Fatalf("terminate backend %d = %v, %v", pid, killed, err)
		}
		s := mustOpen(t, o)
		defer func() { _ = s.Close() }()
		if got := schemaVersion(t, killer, o.Schema); got != n {
			t.Fatalf("schema version after a killed migration = %d, want %d", got, n)
		}
		if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "ok", URL: "http://ok"}); err != nil {
			t.Fatal(err)
		}
	})
}

// TestLockContentionRetries holds a row lock from another session. A
// write waits no longer than the statement timeout and then fails with
// ErrUnavailable; reads go on meanwhile, and once the lock is gone writes
// succeed.
func TestLockContentionRetries(t *testing.T) {
	ctx := context.Background()
	o := options(t, t.TempDir(), pgtest.Schema(t))
	// Create the schema with the default statement bound first: the 300 ms
	// bound below is for the contended write, and on a busy machine the
	// first migration alone can take longer than that.
	migrated := mustOpen(t, o)
	if err := migrated.Close(); err != nil {
		t.Fatal(err)
	}
	o.StatementTimeout = 300 * time.Millisecond
	s := mustOpen(t, o)
	defer func() { _ = s.Close() }()
	if err := s.Settings().Set(ctx, "k", []byte(`"before"`)); err != nil {
		t.Fatal(err)
	}
	c := rawConn(t, pgtest.DSN(t), o.Schema)
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE settings SET value = '"held"' WHERE key = 'k'`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = s.Settings().Set(ctx, "k", []byte(`"during"`))
	took := time.Since(start)
	if !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("write under a held lock = %v, want ErrUnavailable", err)
	}
	if took < o.StatementTimeout || took > 10*time.Second {
		t.Fatalf("write gave up after %s, want within its bound", took)
	}
	t.Logf("write under a held lock: %v after %s", err, took.Round(time.Millisecond))
	if v, err := s.Settings().Get(ctx, "k"); err != nil || string(v) != `"before"` {
		t.Fatalf("read under a held lock = %s, %v", v, err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("readiness under a held lock = %v; a busy lock is not an outage", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Settings().Set(ctx, "k", []byte(`"after"`)); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Settings().Get(ctx, "k"); err != nil || string(v) != `"after"` {
		t.Fatalf("read after the lock = %s, %v", v, err)
	}
}

// TestDiskFullReportsError runs a disposable PostgreSQL server whose
// dashboard tablespace is an 8 MiB tmpfs, fills that disk while the store
// is open, and checks that writes fail with ErrUnavailable, readiness
// fails, stored rows stay readable, and everything recovers once space
// returns.
func TestDiskFullReportsError(t *testing.T) {
	ctx := context.Background()
	var b [18]byte
	_, _ = rand.Read(b[:])
	pass := hex.EncodeToString(b[:])
	pg := storetest.Start(t, []string{"-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=" + pass,
		"--tmpfs", "/ts:rw,size=8m,mode=0700,uid=999,gid=999"}, storetest.Image)
	pg.WaitPostgres(t)
	base := "postgres://postgres:" + pass + "@" + pg.Port(t, "5432/tcp") + "/postgres?sslmode=disable"
	admin := rawConn(t, base, "public")
	if _, err := admin.Exec(ctx, `CREATE TABLESPACE tld_small LOCATION '/ts'`); err != nil {
		t.Fatal(err)
	}
	o := options(t, t.TempDir(), "tld_disk_full")
	o.URL = base + "&default_tablespace=tld_small"
	s := mustOpen(t, o)
	defer func() { _ = s.Close() }()
	a, err := s.Agents().Create(ctx, store.NewAgent{Name: "kept", URL: "http://kept:5000"})
	if err != nil {
		t.Fatal(err)
	}
	pg.Exec(t, "", "sh", "-c", "dd if=/dev/zero of=/ts/ballast bs=64k 2>/dev/null || true")
	// Random text, so a value can't be compressed into the space left.
	var werr error
	for i := range 64 {
		raw := make([]byte, 96<<10)
		_, _ = rand.Read(raw)
		value := []byte(`"` + base64.StdEncoding.EncodeToString(raw) + `"`)
		if werr = s.Settings().Set(ctx, fmt.Sprintf("filler.%d", i), value); werr != nil {
			break
		}
	}
	if werr == nil {
		t.Fatal("writes kept succeeding on a full disk")
	}
	if !errors.Is(werr, store.ErrUnavailable) {
		t.Fatalf("write on a full disk = %v, want ErrUnavailable", werr)
	}
	t.Logf("write on a full disk: %v", werr)
	if err := s.Ping(ctx); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("readiness on a full disk = %v, want ErrUnavailable", err)
	}
	if got, err := s.Agents().Get(ctx, a.ID); err != nil || got.Name != "kept" {
		t.Fatalf("read on a full disk = %+v, %v", got, err)
	}
	pg.Exec(t, "", "rm", "/ts/ballast")
	if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "after", URL: "http://after:5000"}); err != nil {
		t.Fatalf("write after space returned: %v", err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("readiness after space returned: %v", err)
	}
	if list, err := s.Agents().List(ctx); err != nil || len(list) != 2 {
		t.Fatalf("agents after recovery = %d, %v", len(list), err)
	}
}

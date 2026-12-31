package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

const otherID = "fedcba9876543210fedcba9876543210"

func mustOpen(t *testing.T, dir string) *sqlite.Store {
	t.Helper()
	s, err := open(t, dir, installID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func raw(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, sqlite.FileName)+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func TestMigrationsIdempotent(t *testing.T) {
	dir := t.TempDir()
	_ = mustOpen(t, dir).Close()
	read := func() [][2]string {
		rows, err := raw(t, dir).Query(`SELECT name, applied_at FROM schema_migrations ORDER BY version`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out [][2]string
		for rows.Next() {
			var r [2]string
			if err := rows.Scan(&r[0], &r[1]); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	first := read()
	if len(first) == 0 {
		t.Fatal("no migrations recorded")
	}
	_ = mustOpen(t, dir).Close()
	_ = mustOpen(t, dir).Close()
	if again := read(); !slices.Equal(first, again) {
		t.Fatalf("migrations changed on reopen: %v then %v", first, again)
	}
}

func TestDatabaseIdentityMismatchRefused(t *testing.T) {
	dir := t.TempDir()
	_ = mustOpen(t, dir).Close()
	before, err := os.ReadFile(filepath.Join(dir, sqlite.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, dir, otherID); !errors.Is(err, store.ErrIdentityMismatch) {
		t.Fatalf("open with another install ID = %v, want ErrIdentityMismatch", err)
	}
	// The same database carried into a fresh directory (no store.json) is
	// refused by its own identity row.
	moved := t.TempDir()
	if err := os.WriteFile(filepath.Join(moved, sqlite.FileName), before, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := open(t, moved, otherID); !errors.Is(err, store.ErrIdentityMismatch) {
		t.Fatalf("open copied database = %v, want ErrIdentityMismatch", err)
	}
	after, err := os.ReadFile(filepath.Join(moved, sqlite.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, after) {
		t.Fatal("refused database was changed")
	}
}

func TestNewerSchemaRefused(t *testing.T) {
	dir := t.TempDir()
	_ = mustOpen(t, dir).Close()
	db := raw(t, dir)
	if _, err := db.Exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (9999, '9999_future', 'x')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := open(t, dir, installID); !errors.Is(err, store.ErrSchemaTooNew) {
		t.Fatalf("open newer schema = %v, want ErrSchemaTooNew", err)
	}
}

func TestStoreOpenFailureNoFallback(t *testing.T) {
	t.Run("RecordedDatabaseMissing", func(t *testing.T) {
		dir := t.TempDir()
		_ = mustOpen(t, dir).Close()
		for _, suffix := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(filepath.Join(dir, sqlite.FileName+suffix))
		}
		want := entries(t, dir)
		if _, err := open(t, dir, installID); !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("open = %v, want ErrUnavailable", err)
		}
		if got := entries(t, dir); !slices.Equal(got, want) {
			t.Fatalf("files after refused open = %v, want %v", got, want)
		}
	})
	t.Run("DatabaseIsDirectory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, sqlite.FileName), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t, dir, installID); !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("open = %v, want ErrUnavailable", err)
		}
		if got := entries(t, dir); !slices.Equal(got, []string{sqlite.FileName}) {
			t.Fatalf("files after refused open = %v", got)
		}
	})
	t.Run("RecordForAnotherEngine", func(t *testing.T) {
		dir := t.TempDir()
		rec := `{"engine":"postgres","install_id":"` + installID + `","created_at":"2026-12-23T00:00:00Z"}`
		if err := os.WriteFile(filepath.Join(dir, sqlite.RecordName), []byte(rec), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t, dir, installID); !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("open = %v, want ErrUnavailable", err)
		}
		if got := entries(t, dir); !slices.Equal(got, []string{sqlite.RecordName}) {
			t.Fatalf("files after refused open = %v", got)
		}
	})
	t.Run("NotADatabase", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, sqlite.FileName)
		if err := os.WriteFile(path, []byte("not a database, just text that is long enough to be read"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := open(t, dir, installID)
		if !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("open = %v, want ErrUnavailable", err)
		}
		// The readiness report names the damage, not only "unavailable"
		// (T21.4).
		if !errors.Is(err, store.ErrDamaged) || store.PublicMessage(err) != store.ErrDamaged.Error() {
			t.Fatalf("open = %v, public message %q, want ErrDamaged", err, store.PublicMessage(err))
		}
		if got := entries(t, dir); slices.Contains(got, sqlite.RecordName) {
			t.Fatalf("store.json written for an unusable database: %v", got)
		}
	})
}

func TestConcurrentWritersTakeTurns(t *testing.T) {
	dir := t.TempDir()
	a, b := mustOpen(t, dir), mustOpen(t, dir)
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	ctx := context.Background()
	errs := make(chan error, 40)
	for i := range 40 {
		s := a
		if i%2 == 1 {
			s = b
		}
		go func() {
			_, err := s.Agents().Create(ctx, store.NewAgent{Name: "n", URL: "http://n"})
			errs <- err
		}()
	}
	for range 40 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	list, err := a.Agents().List(ctx)
	if err != nil || len(list) != 40 {
		t.Fatalf("agents = %d, %v", len(list), err)
	}
}

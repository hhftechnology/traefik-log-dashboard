package sqlite_test

// Fault tests for the SQLite engine: the v3 start failures reported in
// #180, #189 and discussion #190, interrupted migrations, lock contention,
// a full disk and a corrupt database file. Faults that need another user
// or a size-limited disk run this test binary in a disposable container
// (see storetest.RunHelper); TestMain runs those helper roles.

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

// dirVar names the state directory a helper role uses.
const dirVar = "TLD_TEST_DIR"

func TestMain(m *testing.M) {
	if role := storetest.Role(); role != "" {
		os.Exit(runRole(role, os.Getenv(dirVar)))
	}
	os.Exit(m.Run())
}

// runRole runs one helper role and returns the exit status. Its output is
// read by the test that started it.
func runRole(role, dir string) int {
	var err error
	switch role {
	case "open":
		err = roleOpen(dir)
	case "hold-migration":
		err = roleHoldMigration(dir)
	case "disk-full":
		err = roleDiskFull(dir)
	default:
		err = fmt.Errorf("unknown role %q", role)
	}
	if err != nil {
		fmt.Println("FAIL:", err)
		return 1
	}
	fmt.Println("PASS")
	return 0
}

// roleOpen opens the store in dir and reports the result as
// "result: ready" or "result: <readiness message>: <error>".
func roleOpen(dir string) error {
	s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID, BusyTimeout: 200 * time.Millisecond})
	if err == nil {
		_ = s.Close()
		fmt.Println("result: ready")
		return nil
	}
	fmt.Printf("result: %s :: %v\n", store.PublicMessage(err), err)
	return nil
}

// roleHoldMigration starts migration 1 by hand in a write transaction,
// says so, and waits to be killed before it commits.
func roleHoldMigration(dir string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, sqlite.FileName)+"?mode=rwc&_txlock=immediate&_pragma=journal_mode(WAL)")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join("migrations", "0001_initial.sql"))
	if err != nil {
		return err
	}
	sts := storetest.Statements(string(data))
	for _, st := range sts[:len(sts)/2] {
		if _, err := tx.ExecContext(ctx, st); err != nil {
			return err
		}
	}
	fmt.Println("HOLDING")
	time.Sleep(time.Minute)
	return errors.New("not killed within a minute")
}

// roleDiskFull runs in a container whose state directory is a small
// tmpfs. It fills the disk around an open store and checks that writes
// fail with ErrUnavailable, readiness fails, stored rows stay readable,
// and everything recovers once space returns.
func roleDiskFull(dir string) error {
	ctx := context.Background()
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID})
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = s.Close() }()
	a, err := s.Agents().Create(ctx, store.NewAgent{Name: "kept", URL: "http://kept:5000"})
	if err != nil {
		return fmt.Errorf("first write: %w", err)
	}
	ballast := filepath.Join(dir, "ballast")
	if err := fill(ballast); err != nil {
		return err
	}
	value := []byte(`"` + strings.Repeat("x", 64<<10) + `"`)
	var werr error
	for i := range 64 {
		if werr = s.Settings().Set(ctx, fmt.Sprintf("filler.%d", i), value); werr != nil {
			break
		}
	}
	if werr == nil {
		return errors.New("writes kept succeeding on a full disk")
	}
	if !errors.Is(werr, store.ErrUnavailable) {
		return fmt.Errorf("write on a full disk = %v, want ErrUnavailable", werr)
	}
	fmt.Println("write on a full disk:", werr)
	if err := s.Ping(ctx); !errors.Is(err, store.ErrUnavailable) {
		return fmt.Errorf("readiness on a full disk = %v, want ErrUnavailable", err)
	}
	fmt.Println("readiness on a full disk:", store.PublicMessage(s.Ping(ctx)))
	got, err := s.Agents().Get(ctx, a.ID)
	if err != nil || got.Name != "kept" {
		return fmt.Errorf("read on a full disk = %+v, %v", got, err)
	}
	if err := os.Remove(ballast); err != nil {
		return err
	}
	if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "after", URL: "http://after:5000"}); err != nil {
		return fmt.Errorf("write after space returned: %w", err)
	}
	if err := s.Ping(ctx); err != nil {
		return fmt.Errorf("readiness after space returned: %w", err)
	}
	if err := s.Close(); err != nil {
		return err
	}
	s, err = sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID})
	if err != nil {
		return fmt.Errorf("reopen: %w", err)
	}
	list, err := s.Agents().List(ctx)
	if err != nil || len(list) != 2 {
		return fmt.Errorf("agents after reopen = %d, %v", len(list), err)
	}
	return integrity(dir)
}

// fill writes path until the disk is full.
func fill(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 64<<10)
	for {
		if _, err := f.Write(buf); err != nil {
			_ = f.Sync()
			return nil
		}
	}
}

func integrity(dir string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, sqlite.FileName)+"?mode=ro")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var res string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity_check = %q", res)
	}
	return nil
}

// openResult runs the open role in a container after setup and returns
// its result line.
func openResult(t *testing.T, setup string) string {
	t.Helper()
	out := storetest.RunHelper(t, storetest.Helper{
		Role:    "open",
		Setup:   setup,
		RunArgs: []string{"--tmpfs", "/srv:rw,mode=0755", "-e", dirVar + "=/srv/state"},
	})
	for line := range strings.Lines(out) {
		if r, ok := strings.CutPrefix(strings.TrimSpace(line), "result: "); ok {
			return r
		}
	}
	t.Fatalf("helper printed no result:\n%s", out)
	return ""
}

// wantNotReady checks a refused open: readiness shows the typed
// "unavailable" message and the error says why in readable words.
func wantNotReady(t *testing.T, result, why string) {
	t.Helper()
	t.Logf("open: %s", result)
	msg, detail, _ := strings.Cut(result, " :: ")
	if msg != store.ErrUnavailable.Error() {
		t.Fatalf("open = %q, want readiness %q", result, store.ErrUnavailable.Error())
	}
	if !strings.Contains(detail, why) {
		t.Fatalf("open = %q, want it to say %q", result, why)
	}
}

// TestIssue180And189Regression reproduces, in Go terms, the v3 failure
// reported in #180, #189 and discussion #190: the dashboard crashed at
// start with SQLITE_CANTOPEN ("unable to open database file") when its
// data directory or database file could not be written. v4 must instead
// return a typed error, keep readiness failing with a readable message,
// and never fall back to an empty or in-memory store.
func TestIssue180And189Regression(t *testing.T) {
	t.Run("StateDirNotWritable", func(t *testing.T) {
		r := openResult(t, "mkdir /srv/state && chmod 0755 /srv/state")
		wantNotReady(t, r, "unable to open database file")
	})
	t.Run("DatabaseOwnedByAnotherUser", func(t *testing.T) {
		r := openResult(t, `mkdir /srv/state && chown 65532:65532 /srv/state
: > /srv/state/dashboard.db && chmod 0600 /srv/state/dashboard.db`)
		wantNotReady(t, r, "unable to open database file")
	})
	t.Run("MissingParentDir", func(t *testing.T) {
		parent := t.TempDir()
		_, err := open(t, filepath.Join(parent, "missing", "v4"), installID)
		if !errors.Is(err, store.ErrUnavailable) || store.PublicMessage(err) != store.ErrUnavailable.Error() {
			t.Fatalf("open = %v, want ErrUnavailable", err)
		}
		t.Logf("open: %v", err)
		if got := entries(t, parent); len(got) != 0 {
			t.Fatalf("open created %v", got)
		}
	})
	t.Run("SchemaPrepareOnLockedDatabase", func(t *testing.T) {
		dir := t.TempDir()
		lock, err := sql.Open("sqlite", "file:"+filepath.Join(dir, sqlite.FileName)+"?mode=rwc")
		if err != nil {
			t.Fatal(err)
		}
		lock.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = lock.Close() })
		ctx := context.Background()
		conn, err := lock.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		s, err := sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID, BusyTimeout: 100 * time.Millisecond})
		if s != nil || !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("open on a locked database = %v, %v; want ErrUnavailable and no store", s, err)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Fatalf("open waited %s on the lock", d)
		}
		t.Logf("open: %v", err)
		if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
		s = mustOpen(t, dir)
		defer func() { _ = s.Close() }()
		if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "ok", URL: "http://ok"}); err != nil {
			t.Fatal(err)
		}
	})
}

// TestInterruptedMigrationRecovers stops each migration after each of its
// statements, and kills a process in the middle of migration 1. The next
// start completes the schema; a failed start never leaves part of a
// migration applied.
func TestInterruptedMigrationRecovers(t *testing.T) {
	ctx := context.Background()
	src := sqlite.Migrations
	n := migrationCount(t)
	for v := 1; v <= n; v++ {
		sts := storetest.MigrationStatements(t, src, v)
		for k := range len(sts) + 1 {
			t.Run(fmt.Sprintf("Migration%dAfterStatement%d", v, k), func(t *testing.T) {
				dir := t.TempDir()
				sqlite.SetMigrationSource(t, storetest.CutMigrations(t, src, v, k))
				s, err := open(t, dir, installID)
				if s != nil || !errors.Is(err, store.ErrUnavailable) {
					t.Fatalf("open with a failing migration = %v, %v", s, err)
				}
				db := raw(t, dir)
				if got := version(t, db); got != v-1 {
					t.Fatalf("schema version after failure = %d, want %d", got, v-1)
				}
				if left := present(t, db, storetest.CreatedNames(sts)); len(left) > 0 {
					t.Fatalf("migration %d half applied: %v exist", v, left)
				}
				if v == 1 && slices.Contains(entries(t, dir), sqlite.RecordName) {
					t.Fatalf("%s written for a database that never migrated", sqlite.RecordName)
				}
				_ = db.Close()
				sqlite.SetMigrationSource(t, src)
				s = mustOpen(t, dir)
				defer func() { _ = s.Close() }()
				if got := version(t, raw(t, dir)); got != n {
					t.Fatalf("schema version after recovery = %d, want %d", got, n)
				}
				if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "ok", URL: "http://ok"}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
	t.Run("ProcessKilledMidMigration", func(t *testing.T) {
		dir := t.TempDir()
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "-test.run=^$")
		cmd.Env = append(os.Environ(), storetest.RoleVar+"=hold-migration", dirVar+"="+dir)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(out).ReadString('\n')
		if strings.TrimSpace(line) != "HOLDING" {
			_ = cmd.Process.Kill()
			t.Fatalf("helper said %q, %v", line, err)
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait()
		s := mustOpen(t, dir)
		defer func() { _ = s.Close() }()
		if got := version(t, raw(t, dir)); got != n {
			t.Fatalf("schema version after a killed migration = %d, want %d", got, n)
		}
		if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "ok", URL: "http://ok"}); err != nil {
			t.Fatal(err)
		}
		if err := integrity(dir); err != nil {
			t.Fatal(err)
		}
	})
}

func migrationCount(t *testing.T) int {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("migrations", "*.sql"))
	if err != nil || len(names) == 0 {
		t.Fatalf("migrations: %v %v", names, err)
	}
	return len(names)
}

func version(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	err := db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	if err != nil && strings.Contains(err.Error(), "no such table") {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// present returns which of names exist as tables or indexes.
func present(t *testing.T, db *sql.DB, names []string) []string {
	t.Helper()
	var out []string
	for _, n := range names {
		var c int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, n).Scan(&c); err != nil {
			t.Fatal(err)
		}
		if c > 0 {
			out = append(out, n)
		}
	}
	return out
}

// TestLockContentionRetries holds the write lock from another connection.
// A write retries within its bound and then fails with ErrUnavailable;
// reads go on meanwhile, and once the lock is gone writes succeed and the
// file is intact.
func TestLockContentionRetries(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID, BusyTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Settings().Set(ctx, "k", []byte(`"before"`)); err != nil {
		t.Fatal(err)
	}
	other := raw(t, dir)
	other.SetMaxOpenConns(1)
	conn, err := other.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE settings SET value = '"held"' WHERE key = 'k'`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = s.Settings().Set(ctx, "k", []byte(`"during"`))
	took := time.Since(start)
	if !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("write under a held lock = %v, want ErrUnavailable", err)
	}
	if took < 100*time.Millisecond || took > 10*time.Second {
		t.Fatalf("write gave up after %s, want within its retry bound", took)
	}
	t.Logf("write under a held lock: %v after %s", err, took.Round(time.Millisecond))
	if v, err := s.Settings().Get(ctx, "k"); err != nil || string(v) != `"before"` {
		t.Fatalf("read under a held lock = %s, %v", v, err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("readiness under a held lock = %v; a busy lock is not an outage", err)
	}
	if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if err := s.Settings().Set(ctx, "k", []byte(`"after"`)); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Settings().Get(ctx, "k"); err != nil || string(v) != `"after"` {
		t.Fatalf("read after the lock = %s, %v", v, err)
	}
	if err := integrity(dir); err != nil {
		t.Fatal(err)
	}
}

// TestDiskFullReportsError fills a 4 MiB tmpfs state directory in a
// disposable container while the store is open.
func TestDiskFullReportsError(t *testing.T) {
	out := storetest.RunHelper(t, storetest.Helper{
		Role:    "disk-full",
		RunArgs: []string{"--tmpfs", "/state:rw,size=4m,mode=0700,uid=65532,gid=65532", "-e", dirVar + "=/state"},
	})
	t.Log(strings.TrimSpace(out))
	if !strings.Contains(out, "PASS") {
		t.Fatalf("helper did not pass:\n%s", out)
	}
}

// TestCorruptV4DatabaseNoReset damages the database header. Every start
// fails readiness with ErrUnavailable and every file is left as it was,
// for recovery from a backup.
func TestCorruptV4DatabaseNoReset(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := mustOpen(t, dir)
	if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "kept", URL: "http://kept"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, sqlite.FileName), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("this is no db!!\x00"), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before := storetest.Manifest(t, dir)
	for range 2 {
		s, err := open(t, dir, installID)
		// Readiness names the damage, without a path (T21.4).
		if s != nil || !errors.Is(err, store.ErrUnavailable) || store.PublicMessage(err) != store.ErrDamaged.Error() {
			t.Fatalf("open of a corrupt database = %v, %v; want ErrDamaged (an ErrUnavailable) and no store", s, err)
		}
		t.Logf("open: %v", err)
	}
	storetest.SameManifest(t, before, storetest.Manifest(t, dir))
}

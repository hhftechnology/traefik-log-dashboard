package postgres_test

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const (
	installID = "0123456789abcdef0123456789abcdef"
	otherID   = "fedcba9876543210fedcba9876543210"
)

func options(t *testing.T, dir, schema string) postgres.Options {
	t.Helper()
	return postgres.Options{
		URL:            pgtest.DSN(t),
		Schema:         schema,
		Dir:            dir,
		InstallID:      installID,
		MaxConns:       4,
		StartupTimeout: 30 * time.Second,
	}
}

func mustOpen(t *testing.T, o postgres.Options) *postgres.Store {
	t.Helper()
	s, err := postgres.Open(context.Background(), o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s
}

func TestStoreContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		s := mustOpen(t, options(t, t.TempDir(), pgtest.Schema(t)))
		t.Cleanup(func() { _ = s.Close() })
		return s
	})
}

func TestRestartPreservesV4(t *testing.T) {
	o := options(t, t.TempDir(), pgtest.Schema(t))
	storetest.RunRestart(t, func(t *testing.T) store.Store { return mustOpen(t, o) })
}

// TestConcurrentMigrationAdvisoryLock starts several stores on one empty
// schema at once. The advisory lock makes them take turns: every start
// succeeds and the schema holds one migration row per version and one
// identity row.
func TestConcurrentMigrationAdvisoryLock(t *testing.T) {
	schema := pgtest.Schema(t)
	const n = 4
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	stores := make([]*postgres.Store, n)
	for i := range n {
		o := options(t, t.TempDir(), schema)
		wg.Go(func() {
			<-start
			stores[i], errs[i] = postgres.Open(context.Background(), o)
		})
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		defer func() { _ = stores[i].Close() }()
	}
	conn := pgtest.Conn(t)
	ctx := context.Background()
	var versions, maxVersion, identities int
	if err := conn.QueryRow(ctx, `SELECT count(*), max(version) FROM `+schema+`.schema_migrations`).Scan(&versions, &maxVersion); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM `+schema+`.store_identity`).Scan(&identities); err != nil {
		t.Fatal(err)
	}
	if versions != maxVersion || versions < 1 || identities != 1 {
		t.Fatalf("migration rows = %d (max %d), identity rows = %d", versions, maxVersion, identities)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	o := options(t, t.TempDir(), pgtest.Schema(t))
	_ = mustOpen(t, o).Close()
	read := func() string {
		var out string
		err := pgtest.Conn(t).QueryRow(context.Background(),
			`SELECT string_agg(version || ':' || applied_at, ',' ORDER BY version) FROM `+o.Schema+`.schema_migrations`).Scan(&out)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := read()
	_ = mustOpen(t, o).Close()
	if after := read(); after != before {
		t.Fatalf("reopen changed migrations: %s -> %s", before, after)
	}
}

// TestIdentityMismatch: a schema that belongs to another install is
// refused and left as it is.
func TestIdentityMismatch(t *testing.T) {
	schema := pgtest.Schema(t)
	_ = mustOpen(t, options(t, t.TempDir(), schema)).Close()
	o := options(t, t.TempDir(), schema)
	o.InstallID = otherID
	if _, err := postgres.Open(context.Background(), o); !errors.Is(err, store.ErrIdentityMismatch) {
		t.Fatalf("open for another install = %v, want ErrIdentityMismatch", err)
	}
	if entries(t, o.Dir) != "" {
		t.Fatalf("state directory written after a refusal: %s", entries(t, o.Dir))
	}
}

// TestRecordedDatabaseGoneIsRefused: once the state directory records a
// database, an empty schema in its place is refused instead of initialized.
func TestRecordedDatabaseGoneIsRefused(t *testing.T) {
	dir := t.TempDir()
	o := options(t, dir, pgtest.Schema(t))
	_ = mustOpen(t, o).Close()
	o.Schema = pgtest.Schema(t)
	_, err := postgres.Open(context.Background(), o)
	if !errors.Is(err, store.ErrUnavailable) || !strings.Contains(err.Error(), "holds no dashboard state") {
		t.Fatalf("open on an empty schema = %v", err)
	}
	var exists bool
	if err := pgtest.Conn(t).QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, o.Schema).Scan(&exists); err != nil || exists {
		t.Fatalf("empty schema was created: %v, %v", exists, err)
	}
}

func TestRecordOfOtherEngineIsRefused(t *testing.T) {
	dir := t.TempDir()
	rec := `{"engine":"sqlite","install_id":"` + installID + `","created_at":"2026-12-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, postgres.RecordName), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.Open(context.Background(), options(t, dir, pgtest.Schema(t)))
	if !errors.Is(err, store.ErrUnavailable) || !strings.Contains(err.Error(), `"sqlite"`) {
		t.Fatalf("open over a SQLite record = %v", err)
	}
}

func TestSchemaTooNew(t *testing.T) {
	o := options(t, t.TempDir(), pgtest.Schema(t))
	_ = mustOpen(t, o).Close()
	if _, err := pgtest.Conn(t).Exec(context.Background(),
		`INSERT INTO `+o.Schema+`.schema_migrations (version, name, applied_at) VALUES (999, '0999_future', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.Open(context.Background(), o); !errors.Is(err, store.ErrSchemaTooNew) {
		t.Fatalf("open = %v, want ErrSchemaTooNew", err)
	}
}

// closedPort returns an address where nothing listens.
func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// TestStartupRetriesThenUnavailable: an unreachable database is retried
// until the startup deadline, then reported as unavailable, with nothing
// written in the state directory.
func TestStartupRetriesThenUnavailable(t *testing.T) {
	dir := t.TempDir()
	o := postgres.Options{
		URL:            "postgres://tld:not-a-real-password@" + closedPort(t) + "/tld?sslmode=disable",
		Dir:            dir,
		InstallID:      installID,
		StartupTimeout: 1500 * time.Millisecond,
		ConnectTimeout: time.Second,
	}
	began := time.Now()
	_, err := postgres.Open(context.Background(), o)
	took := time.Since(began)
	if !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("open = %v, want ErrUnavailable", err)
	}
	if took < time.Second || took > 10*time.Second {
		t.Fatalf("gave up after %s, want about the 1.5s deadline", took)
	}
	if strings.Contains(err.Error(), "not-a-real-password") || strings.Contains(err.Error(), "postgres://") {
		t.Fatalf("error holds the URL: %v", err)
	}
	if entries(t, dir) != "" {
		t.Fatalf("state directory written: %s", entries(t, dir))
	}
}

// TestErrorsHoldNoCredentials: a wrong password is refused at once, not
// retried, and the error names neither the URL nor the password.
func TestErrorsHoldNoCredentials(t *testing.T) {
	dsn := pgtest.DSN(t)
	const wrong = "wrong-password-for-this-test"
	o := options(t, t.TempDir(), pgtest.Schema(t))
	o.URL = withPassword(t, dsn, wrong)
	began := time.Now()
	_, err := postgres.Open(context.Background(), o)
	if err == nil {
		t.Fatal("open with a wrong password succeeded")
	}
	if time.Since(began) > 10*time.Second {
		t.Fatalf("a refused password was retried for %s", time.Since(began))
	}
	for _, leak := range []string{wrong, o.URL, dsn} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error holds a credential: %v", err)
		}
	}
	t.Logf("redacted error: %v", err)
}

func withPassword(t *testing.T, dsn, pw string) string {
	t.Helper()
	at := strings.LastIndex(dsn, "@")
	scheme := strings.Index(dsn, "://")
	if at < 0 || scheme < 0 {
		t.Fatalf("%s must be a URL with a user for this test", pgtest.DSNVar)
	}
	userinfo := dsn[scheme+3 : at]
	user, _, _ := strings.Cut(userinfo, ":")
	return dsn[:scheme+3] + user + ":" + pw + dsn[at:]
}

// TestReconnectAfterDatabaseRestart restarts the dedicated database server
// under an open store. While it is down, calls return ErrUnavailable and nothing
// else; once it is back, the same store serves again with no restart of
// its own, and the data is still there.
func TestReconnectAfterDatabaseRestart(t *testing.T) {
	dsn, restart := pgtest.Restartable(t)
	o := options(t, t.TempDir(), pgtest.SchemaOn(t, dsn))
	o.URL = dsn
	s := mustOpen(t, o)
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	a, err := s.Agents().Create(ctx, store.NewAgent{Name: "edge", URL: "http://edge:5000"})
	if err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var mu sync.Mutex
	var seen []error
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := s.Agents().List(cctx)
			cancel()
			if err != nil {
				mu.Lock()
				seen = append(seen, err)
				mu.Unlock()
			}
		}
	}()
	out, err := exec.CommandContext(ctx, "sh", "-c", restart).CombinedOutput()
	if err != nil {
		close(stop)
		t.Fatalf("restart command failed: %v: %s", err, out)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.Ping(cctx)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			close(stop)
			t.Fatalf("store did not recover within 60s: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	close(stop)
	<-done

	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("no call failed while the database restarted; the test did not see the outage")
	}
	for _, err := range seen {
		if !errors.Is(err, store.ErrUnavailable) {
			t.Fatalf("call during the outage = %v, want ErrUnavailable", err)
		}
	}
	got, err := s.Agents().Get(ctx, a.ID)
	if err != nil || got.Name != "edge" {
		t.Fatalf("after restart: %+v, %v", got, err)
	}
	if _, err := s.Agents().Create(ctx, store.NewAgent{Name: "after", URL: "http://after"}); err != nil {
		t.Fatalf("write after restart: %v", err)
	}
	t.Logf("calls failed during the outage: %d, first: %v", len(seen), seen[0])
}

func entries(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return strings.Join(names, ",")
}

func TestSetupSurvivesRestartPostgres(t *testing.T) {
	o := options(t, t.TempDir(), pgtest.Schema(t))
	storetest.RunSetupRestart(t, func(t *testing.T) store.Store { return mustOpen(t, o) })
}

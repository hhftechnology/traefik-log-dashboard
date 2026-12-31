package storeopen_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storeopen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const installID = "0123456789abcdef0123456789abcdef"

func sqliteSettings() config.StoreSettings { return config.StoreSettings{Engine: config.StoreSQLite} }

func postgresSettings(t *testing.T) config.StoreSettings {
	t.Helper()
	return config.StoreSettings{
		Engine: config.StorePostgres, DatabaseURL: pgtest.DSN(t), Schema: pgtest.Schema(t),
		MaxConns: 4, StartupTimeout: 30 * time.Second,
	}
}

// TestStoreContract runs the same contract suite against both engines, as
// the server opens them.
func TestStoreContract(t *testing.T) {
	for _, engine := range []struct {
		name     string
		settings func(*testing.T) config.StoreSettings
	}{
		{"sqlite", func(*testing.T) config.StoreSettings { return sqliteSettings() }},
		{"postgres", postgresSettings},
	} {
		t.Run(engine.name, func(t *testing.T) {
			storetest.Run(t, func(t *testing.T) store.Store {
				s, _, err := storeopen.Open(context.Background(), engine.settings(t), t.TempDir(), installID)
				if err != nil {
					t.Fatal(err)
				}
				if s.Engine() != engine.name {
					t.Fatalf("engine = %s, want %s", s.Engine(), engine.name)
				}
				t.Cleanup(func() { _ = s.Close() })
				return s
			})
		})
	}
}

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

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// TestPostgresUnavailableNoFallback points PostgreSQL at a closed port: the
// open fails as unavailable, and no SQLite database, or anything else,
// appears in the state directory in its place.
func TestPostgresUnavailableNoFallback(t *testing.T) {
	dir := t.TempDir()
	const pw = "no-fallback-password"
	s := config.StoreSettings{
		Engine:         config.StorePostgres,
		DatabaseURL:    "postgres://tld:" + pw + "@" + closedPort(t) + "/tld?sslmode=disable",
		Schema:         "public",
		StartupTimeout: time.Second, ConnectTimeout: time.Second,
	}
	st, attrs, err := storeopen.Open(context.Background(), s, dir, installID)
	if st != nil || attrs != nil {
		t.Fatal("a store was opened")
	}
	if !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), pw) {
		t.Fatalf("error holds the password: %v", err)
	}
	if got := names(t, dir); len(got) != 0 {
		t.Fatalf("state directory holds %v after a failed PostgreSQL open", got)
	}
}

// TestSQLiteBuildHasNoPostgresRequirement: the default engine starts with
// no database URL and no network, even when PG* variables point at a
// server that does not exist.
func TestSQLiteBuildHasNoPostgresRequirement(t *testing.T) {
	t.Setenv("PGHOST", closedPort(t))
	t.Setenv("DATABASE_URL", "postgres://nobody@"+closedPort(t)+"/none")
	cfg, err := config.Load(func(k string) (string, bool) { return os.LookupEnv(k) })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Store().Engine != config.StoreSQLite {
		t.Fatalf("default engine = %q", cfg.Store().Engine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	s, attrs, err := storeopen.Open(ctx, cfg.Store(), dir, installID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if s.Engine() != "sqlite" || !slices.Contains(attrs, any("sqlite")) {
		t.Fatalf("engine = %s, attrs = %v", s.Engine(), attrs)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); !slices.Contains(got, "dashboard.db") {
		t.Fatalf("state directory = %v", got)
	}
}

// TestEnginesDoNotShareAStateDirectory: once one engine owns a state
// directory, the other refuses it instead of starting empty.
func TestEnginesDoNotShareAStateDirectory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, _, err := storeopen.Open(ctx, sqliteSettings(), dir, installID)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, _, err := storeopen.Open(ctx, postgresSettings(t), dir, installID); !errors.Is(err, store.ErrOtherEngine) ||
		store.PublicMessage(err) != store.ErrOtherEngine.Error() {
		t.Fatalf("postgres over a SQLite state directory = %v", err)
	}

	dir = t.TempDir()
	s, _, err = storeopen.Open(ctx, postgresSettings(t), dir, installID)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, _, err := storeopen.Open(ctx, sqliteSettings(), dir, installID); !errors.Is(err, store.ErrOtherEngine) ||
		store.PublicMessage(err) != store.ErrOtherEngine.Error() {
		t.Fatalf("sqlite over a PostgreSQL state directory = %v", err)
	}
	if slices.Contains(names(t, dir), "dashboard.db") {
		t.Fatal("SQLite database created over a PostgreSQL state directory")
	}
}

func TestURLFile(t *testing.T) {
	ctx := context.Background()
	secrets := t.TempDir()
	file := filepath.Join(secrets, "db.url")
	if err := os.WriteFile(file, []byte(pgtest.DSN(t)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := postgresSettings(t)
	s.DatabaseURL = "postgres://ignored@" + closedPort(t) + "/ignored?sslmode=disable"
	s.DatabaseURLFile = file
	st, attrs, err := storeopen.Open(ctx, s, t.TempDir(), installID)
	if err != nil {
		t.Fatalf("open from the URL file: %v", err)
	}
	_ = st.Close()
	for _, a := range attrs {
		if v, ok := a.(string); ok && strings.Contains(v, "://") {
			t.Fatalf("log attributes hold a URL: %v", attrs)
		}
	}

	for name, content := range map[string]*string{"missing": nil, "empty": new("  \n")} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "db.url")
			if content != nil {
				if err := os.WriteFile(path, []byte(*content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s.DatabaseURLFile = path
			_, _, err := storeopen.Open(ctx, s, t.TempDir(), installID)
			var ce *storeopen.ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want a ConfigError", err)
			}
		})
	}
}

func TestBadURLIsConfigError(t *testing.T) {
	s := config.StoreSettings{Engine: config.StorePostgres, DatabaseURL: "postgres://u:hidden-pw@db:notaport/x", Schema: "public"}
	_, _, err := storeopen.Open(context.Background(), s, t.TempDir(), installID)
	var ce *storeopen.ConfigError
	if !errors.As(err, &ce) || strings.Contains(err.Error(), "hidden-pw") {
		t.Fatalf("err = %v, want a ConfigError without the URL", err)
	}
}

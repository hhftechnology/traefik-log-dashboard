// Package pgtest gives tests a disposable PostgreSQL. Only test files
// import it.
//
// TLD_TEST_POSTGRES_DSN names the database: a disposable one, never a
// database that holds anything else. The reconnection test restarts a
// server, and other packages' tests run at the same time, so it uses a
// second disposable server of its own: TLD_TEST_POSTGRES_RESTART_DSN names
// it and TLD_TEST_POSTGRES_RESTART is the shell command that restarts it.
// A required
// suite that is skipped counts as failed, so a missing variable fails the
// test with instructions instead of skipping it.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// The environment variables the tests read.
const (
	DSNVar        = "TLD_TEST_POSTGRES_DSN"
	RestartDSNVar = "TLD_TEST_POSTGRES_RESTART_DSN"
	RestartVar    = "TLD_TEST_POSTGRES_RESTART"
)

const howTo = `start two disposable PostgreSQL servers and point the tests at them, for example:
  docker run -d --rm --label tld-v4-test --name tld-v4-pg -p 55432:5432 -e POSTGRES_PASSWORD="$PGPASS" postgres:19.0-trixie
  docker run -d --rm --label tld-v4-test --name tld-v4-pg-restart -p 55433:5432 -e POSTGRES_PASSWORD="$PGPASS" postgres:19.0-trixie
  export ` + DSNVar + `="postgres://postgres:$PGPASS@127.0.0.1:55432/postgres?sslmode=disable"
  export ` + RestartDSNVar + `="postgres://postgres:$PGPASS@127.0.0.1:55433/postgres?sslmode=disable"
  export ` + RestartVar + `="docker restart tld-v4-pg-restart"
scripts/postgres-test.sh does this. The PostgreSQL suite is required and is never skipped.`

// DSN returns the test database's connection string or fails the test.
func DSN(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv(DSNVar)
	if dsn == "" {
		t.Fatalf("%s is not set: %s", DSNVar, howTo)
	}
	return dsn
}

// Restartable returns the dedicated server's connection string and the
// command that restarts it, or fails the test.
func Restartable(t testing.TB) (dsn, restart string) {
	t.Helper()
	dsn, restart = os.Getenv(RestartDSNVar), os.Getenv(RestartVar)
	if dsn == "" || restart == "" {
		t.Fatalf("%s and %s must both be set: %s", RestartDSNVar, RestartVar, howTo)
	}
	return dsn, restart
}

// Schema returns a new schema name, unique to this test, and drops the
// schema when the test ends. The store creates it.
func Schema(t testing.TB) string {
	t.Helper()
	return SchemaOn(t, DSN(t))
}

// SchemaOn is Schema on the server dsn names.
func SchemaOn(t testing.TB, dsn string) string {
	t.Helper()
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "t_" + hex.EncodeToString(b[:])
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Errorf("drop schema %s: %v", name, err)
			return
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, `DROP SCHEMA IF EXISTS `+pgx.Identifier{name}.Sanitize()+` CASCADE`); err != nil {
			t.Errorf("drop schema %s: %v", name, err)
		}
	})
	return name
}

// Conn opens a direct connection for checks the store does not offer.
func Conn(t testing.TB) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, DSN(t))
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

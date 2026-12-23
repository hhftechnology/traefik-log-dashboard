package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
)

type cli struct {
	t   *testing.T
	env map[string]string
}

func (c cli) run(args ...string) (int, string, string) {
	c.t.Helper()
	var out, errOut bytes.Buffer
	code, ok := runCommand(args, func(k string) (string, bool) { v, ok := c.env[k]; return v, ok }, &out, &errOut)
	if !ok {
		c.t.Fatalf("%v was not taken as a subcommand", args)
	}
	return code, out.String(), errOut.String()
}

// TestBackupRestoreCommands drives the subcommands as an operator would:
// a backup among v3 files is refused, a backup under <data>/v4 is written
// and verifies, a restore beside a running dashboard is refused and
// changes nothing, and with the dashboard stopped it restores and keeps
// the replaced database.
func TestBackupRestoreCommands(t *testing.T) {
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "dashboard.db"), []byte("synthetic v3 database"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	log, _ := newLog()
	st, err := openState(ctx, options(data), func(string, httpapi.CheckFunc) {}, log)
	if err != nil || st == nil {
		t.Fatalf("openState: %v", err)
	}
	s := openSQLiteStore(t, ctx, st, func(string, httpapi.CheckFunc) {}, log)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	c := cli{t: t, env: map[string]string{"DASHBOARD_DATA_DIR": data}}

	if code, _, stderr := c.run("backup", "--out", filepath.Join(data, "b.db")); code != 2 || !strings.Contains(stderr, "v3 files") {
		t.Fatalf("backup among v3 files = %d %q", code, stderr)
	}
	dir := filepath.Join(data, "v4", "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(dir, "b.db")
	if code, stdout, stderr := c.run("backup", "--out", b); code != 0 || !strings.Contains(stdout, "backup written: engine sqlite") {
		t.Fatalf("backup = %d %q %q", code, stdout, stderr)
	}
	if code, _, stderr := c.run("backup", "--verify", b); code != 0 {
		t.Fatalf("verify = %d %q", code, stderr)
	}
	if code, _, _ := c.run("backup", "--out", b, "--verify", b); code != 2 {
		t.Fatalf("two actions = %d, want usage", code)
	}

	release, err := statedir.HoldService(ctx, st, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := c.run("restore", "--in", b); code != 1 || !strings.Contains(stderr, "Stop the dashboard") {
		t.Fatalf("restore beside a running dashboard = %d %q", code, stderr)
	}
	release()
	code, stdout, stderr := c.run("restore", "--in", b)
	if code != 0 || !strings.Contains(stdout, "dashboard.db.pre-restore-") {
		t.Fatalf("restore = %d %q %q", code, stdout, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(data, "dashboard.db")); err != nil || string(got) != "synthetic v3 database" {
		t.Fatalf("v3 file changed: %q, %v", got, err)
	}
}

func TestBackupCommandPostgresProcedure(t *testing.T) {
	data := t.TempDir()
	ctx := context.Background()
	log, _ := newLog()
	if _, err := openState(ctx, options(data), func(string, httpapi.CheckFunc) {}, log); err != nil {
		t.Fatal(err)
	}
	c := cli{t: t, env: map[string]string{
		"DASHBOARD_DATA_DIR": data, "DASHBOARD_STORE": "postgres",
		"DASHBOARD_DATABASE_URL": "postgres://u:secret-password@db.invalid/d", "DASHBOARD_DATABASE_SCHEMA": "tld",
	}}
	code, stdout, stderr := c.run("backup", "--out", filepath.Join(t.TempDir(), "b.dump"))
	if code != 2 || !strings.Contains(stderr, "pg_dump --format=custom --schema=tld") || strings.Contains(stdout+stderr, "secret-password") {
		t.Fatalf("postgres backup --out = %d %q %q", code, stdout, stderr)
	}
}

func TestNoSubcommandStartsServer(t *testing.T) {
	if _, ok := runCommand(nil, func(string) (string, bool) { return "", false }, &bytes.Buffer{}, &bytes.Buffer{}); ok {
		t.Fatal("no arguments taken as a subcommand")
	}
}

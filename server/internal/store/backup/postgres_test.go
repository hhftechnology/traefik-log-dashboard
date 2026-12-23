package backup_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/backup"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

func openPostgres(t *testing.T, st *statedir.State, dsn, schema string) *postgres.Store {
	t.Helper()
	s, err := postgres.Open(context.Background(), postgres.Options{URL: dsn, Schema: schema, Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatalf("postgres.Open: %v", err)
	}
	return s
}

// pgTool runs a PostgreSQL client tool from the pinned server image, as the
// operator's procedure does, with dir mounted at /b. The URL goes in the
// environment, never on the command line.
func pgTool(t *testing.T, dsn, dir, script string) {
	t.Helper()
	storetest.Docker(t, "run", "--rm", "--label", storetest.Label, "--network", "host",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-e", "PGURL="+dsn, "-v", dir+":/b", "--entrypoint", "sh", storetest.Image, "-c", script)
}

// dump makes a custom-format dump of schema with pg_dump and seals it.
func dump(t *testing.T, s *postgres.Store, dsn, schema string) string {
	t.Helper()
	dir := t.TempDir()
	start := time.Now()
	pgTool(t, dsn, dir, `pg_dump --format=custom --schema=`+schema+` --file=/b/dashboard.dump -d "$PGURL"`)
	file := filepath.Join(dir, "dashboard.dump")
	h, err := backup.Seal(context.Background(), s, file, nil)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	t.Logf("pg_dump and seal of %d bytes took %s", h.Size, time.Since(start))
	return file
}

// setSchemaVersion rewrites the sidecar's schema version, as a dump sealed
// by another release would have it.
func setSchemaVersion(t *testing.T, file string, version int) {
	t.Helper()
	data, err := os.ReadFile(backup.SidecarPath(file))
	ok(t, err)
	var h map[string]any
	ok(t, json.Unmarshal(data, &h))
	h["schema_version"] = version
	data, err = json.Marshal(h)
	ok(t, err)
	ok(t, os.WriteFile(backup.SidecarPath(file), data, 0o600))
}

func TestRestoreRoundTripPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.DSN(t)
	schema := pgtest.Schema(t)
	st, _ := newState(t)
	s := openPostgres(t, st, dsn, schema)
	seed(t, s)
	want := readAll(t, s)
	file := dump(t, s, dsn, schema)
	h := must[backup.Header](t)(backup.Verify(ctx, file))
	if h.Engine != backup.EnginePostgres || h.PostgresSchema != schema || h.InstallID != st.Marker.InstallID {
		t.Fatalf("header = %+v", h)
	}
	mutate(t, s)
	closeStore(t, s)

	opts := backup.RestoreOptions{State: st, In: file, PostgresSchema: schema}
	release, err := statedir.HoldService(ctx, st, time.Second)
	ok(t, err)
	if _, err := backup.CheckPostgres(ctx, opts); !errors.Is(err, statedir.ErrInUse) {
		t.Fatalf("check beside a running dashboard = %v, want ErrInUse", err)
	}
	release()
	if _, err := backup.CheckPostgres(ctx, backup.RestoreOptions{State: st, In: file, PostgresSchema: "other"}); !errors.Is(err, backup.ErrEngine) {
		t.Fatalf("check against another schema = %v, want ErrEngine", err)
	}
	must[backup.Header](t)(backup.CheckPostgres(ctx, opts))
	pgTool(t, dsn, filepath.Dir(file), `pg_restore --clean --if-exists --no-owner --single-transaction -d "$PGURL" /b/dashboard.dump`)

	s = openPostgres(t, st, dsn, schema)
	defer closeStore(t, s)
	sameContents(t, readAll(t, s), want)
	ok(t, s.Ping(ctx))
}

func TestRestoreRejectsNewerSchemaPostgres(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.DSN(t)
	schema := pgtest.Schema(t)
	st, _ := newState(t)
	s := openPostgres(t, st, dsn, schema)
	seed(t, s)
	file := dump(t, s, dsn, schema)
	closeStore(t, s)

	known, err := postgres.KnownVersion()
	ok(t, err)
	setSchemaVersion(t, file, known+1)
	if _, err := backup.CheckPostgres(ctx, backup.RestoreOptions{State: st, In: file, PostgresSchema: schema}); !errors.Is(err, backup.ErrNewerSchema) {
		t.Fatalf("check of a newer schema = %v, want ErrNewerSchema", err)
	}
	setSchemaVersion(t, file, known)
	other, _ := newState(t)
	if _, err := backup.CheckPostgres(ctx, backup.RestoreOptions{State: other, In: file, PostgresSchema: schema}); !errors.Is(err, backup.ErrOtherInstall) {
		t.Fatalf("check of another install's dump = %v, want ErrOtherInstall", err)
	}
}

func TestSealRefusesOtherFiles(t *testing.T) {
	dsn := pgtest.DSN(t)
	schema := pgtest.Schema(t)
	st, _ := newState(t)
	s := openPostgres(t, st, dsn, schema)
	defer closeStore(t, s)
	file := filepath.Join(t.TempDir(), "not-a-dump")
	ok(t, os.WriteFile(file, []byte("SQLite format 3\x00"), 0o600))
	if _, err := backup.Seal(context.Background(), s, file, nil); !errors.Is(err, backup.ErrDamaged) {
		t.Fatalf("seal of a non-dump = %v, want ErrDamaged", err)
	}
}

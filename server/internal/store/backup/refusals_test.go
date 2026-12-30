package backup_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/backup"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// TestBackupRefusals checks a backup that can't be made: it fails and
// leaves nothing beside the place it was to go.
func TestBackupRefusals(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	empty := filepath.Join(t.TempDir(), "copy.db")
	if _, err := backup.SQLite(ctx, st.Dir, empty, nil); !errors.Is(err, store.ErrUnavailable) {
		t.Errorf("backup without a database = %v", err)
	}
	closeStore(t, openSQLite(t, st))
	gone := filepath.Join(t.TempDir(), "missing", "copy.db")
	if _, err := backup.SQLite(ctx, st.Dir, gone, nil); err == nil {
		t.Error("a backup went to a missing directory")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := backup.SQLite(stopped, st.Dir, empty, nil); err == nil {
		t.Error("a stopped backup succeeded")
	}
	if left := must[[]os.DirEntry](t)(os.ReadDir(filepath.Dir(empty))); len(left) != 0 {
		t.Errorf("failed backups left %v", left)
	}

	// Not a database, and a database that is not the dashboard's.
	path := filepath.Join(st.Dir, sqlite.FileName)
	ok(t, os.WriteFile(path, []byte(strings.Repeat("synthetic text ", 500)), 0o600))
	if _, err := backup.SQLite(ctx, st.Dir, empty, nil); err == nil {
		t.Error("text was backed up as a database")
	}
	ok(t, os.WriteFile(path, nil, 0o600))
	if _, err := backup.SQLite(ctx, st.Dir, empty, nil); !errors.Is(err, backup.ErrDamaged) {
		t.Errorf("backup of an empty database = %v, want ErrDamaged", err)
	}
}

// TestSidecarProblems checks each way a sidecar can contradict its file.
func TestSidecarProblems(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	closeStore(t, openSQLite(t, st))
	out := backupFile(t)
	good := must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	for name, c := range map[string]struct {
		change func(h *backup.Header)
		want   error
	}{
		"newer format":   {func(h *backup.Header) { h.FormatVersion = backup.FormatVersion + 1 }, backup.ErrSidecar},
		"unknown engine": {func(h *backup.Header) { h.Engine = "synthetic" }, backup.ErrSidecar},
		"no install":     {func(h *backup.Header) { h.InstallID = "" }, backup.ErrSidecar},
		"other file":     {func(h *backup.Header) { h.File = "other.db" }, backup.ErrChecksum},
		"other install":  {func(h *backup.Header) { h.InstallID = strings.Repeat("0", 32) }, backup.ErrChecksum},
		"other kind":     {func(h *backup.Header) { h.Engine = backup.EnginePostgres }, backup.ErrDamaged},
	} {
		h := good
		c.change(&h)
		ok(t, os.WriteFile(backup.SidecarPath(out), must[[]byte](t)(json.Marshal(h)), 0o600))
		if _, err := backup.Verify(ctx, out); !errors.Is(err, c.want) {
			t.Errorf("%s = %v, want %v", name, err, c.want)
		}
	}
	ok(t, os.WriteFile(backup.SidecarPath(out), []byte("{"), 0o600))
	if _, err := backup.Verify(ctx, out); !errors.Is(err, backup.ErrSidecar) {
		t.Errorf("unreadable sidecar = %v", err)
	}
	ok(t, os.WriteFile(backup.SidecarPath(out), must[[]byte](t)(json.Marshal(good)), 0o600))
	ok(t, os.Remove(out))
	if _, err := backup.Verify(ctx, out); err == nil {
		t.Error("a missing backup was verified")
	}
}

// TestRestoreChecksTheRecord: the state directory's record of its engine
// decides which backup it takes, and an unreadable record stops a restore.
func TestRestoreChecksTheRecord(t *testing.T) {
	ctx := context.Background()
	st, _ := newState(t)
	closeStore(t, openSQLite(t, st))
	out := backupFile(t)
	must[backup.Header](t)(backup.SQLite(ctx, st.Dir, out, nil))
	before := must[[]byte](t)(os.ReadFile(filepath.Join(st.Dir, sqlite.FileName)))
	o := backup.RestoreOptions{State: st, In: out}
	record := filepath.Join(st.Dir, sqlite.RecordName)
	ok(t, os.WriteFile(record, []byte(`{"engine":"postgres"}`), 0o600))
	if _, err := backup.RestoreSQLite(ctx, o); !errors.Is(err, backup.ErrEngine) {
		t.Errorf("SQLite restore into a PostgreSQL state = %v", err)
	}
	if _, err := backup.CheckPostgres(ctx, o); !errors.Is(err, backup.ErrEngine) {
		t.Errorf("PostgreSQL restore of a SQLite backup = %v", err)
	}
	ok(t, os.WriteFile(record, []byte(`{`), 0o600))
	if _, err := backup.RestoreSQLite(ctx, o); err == nil {
		t.Error("restored beside an unreadable record")
	}
	ok(t, os.Remove(record))
	ok(t, os.Mkdir(record, 0o700))
	if _, err := backup.RestoreSQLite(ctx, o); err == nil {
		t.Error("restored beside a record that is a directory")
	}
	if after := must[[]byte](t)(os.ReadFile(filepath.Join(st.Dir, sqlite.FileName))); string(after) != string(before) {
		t.Error("a refused restore changed the database")
	}
}

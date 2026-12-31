package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// PreRestoreInfix names what a restore keeps of the replaced database:
// dashboard.db.pre-restore-<UTC time>, with its -wal and -shm files. The
// operator removes it once the restored state is checked.
const PreRestoreInfix = ".pre-restore-"

// RestoreOptions configures a restore.
type RestoreOptions struct {
	// State is the dashboard's v4 state directory, from statedir.Inspect.
	State *statedir.State
	// In is the backup file; its sidecar is In + ".json".
	In string
	// AcceptOtherInstall allows a backup made by another install. The
	// restored database is then adopted by this install.
	AcceptOtherInstall bool
	// PostgresSchema is the configured schema, for a PostgreSQL check.
	PostgresSchema string
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
}

// Result says what a SQLite restore did.
type Result struct {
	Header Header
	// Kept is the base name the replaced database was renamed to, or ""
	// when there was none.
	Kept string
	// Adopted is true when the backup's install ID was replaced by this
	// install's.
	Adopted bool
}

// check applies the rules every restore shares: the file matches its
// sidecar, it was made by engine, its schema is not newer than this
// release and it belongs to this install unless accepted.
func check(ctx context.Context, o RestoreOptions, engine string, known int) (Header, error) {
	h, err := Verify(ctx, o.In)
	if err != nil {
		return Header{}, err
	}
	if h.Engine != engine {
		return Header{}, fmt.Errorf("%w: backup is %s, this dashboard uses %s", ErrEngine, h.Engine, engine)
	}
	if h.SchemaVersion > known {
		return Header{}, fmt.Errorf("%w: backup is at version %d, this release knows %d", ErrNewerSchema, h.SchemaVersion, known)
	}
	if h.InstallID != o.State.Marker.InstallID && !o.AcceptOtherInstall {
		return Header{}, fmt.Errorf("%w: backup belongs to install %s, this state directory to %s; pass --accept-other-install to adopt it",
			ErrOtherInstall, h.InstallID, o.State.Marker.InstallID)
	}
	return h, nil
}

// RestoreSQLite replaces the state directory's SQLite database with the
// backup. It refuses while a dashboard runs on the directory
// (statedir.ErrInUse) and holds the service lock throughout, so a
// dashboard that starts meanwhile waits. The replaced database is kept
// beside it as dashboard.db.pre-restore-<time>. A backup at an older
// schema is restored as it is; the next start migrates it forward.
func RestoreSQLite(ctx context.Context, o RestoreOptions) (Result, error) {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	release, err := statedir.LockExclusive(o.State)
	if err != nil {
		return Result{}, err
	}
	defer release()
	dir := o.State.Dir
	if err := checkRecord(dir, EngineSQLite); err != nil {
		return Result{}, err
	}
	known, err := sqlite.KnownVersion()
	if err != nil {
		return Result{}, err
	}
	h, err := check(ctx, o, EngineSQLite, known)
	if err != nil {
		return Result{}, err
	}
	res := Result{Header: h}

	dst := filepath.Join(dir, sqlite.FileName)
	tmp, err := tempPath(dst)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := copyFile(o.In, tmp); err != nil {
		return Result{}, err
	}
	if h.InstallID != o.State.Marker.InstallID {
		if err := adopt(ctx, tmp, o.State.Marker.InstallID); err != nil {
			return Result{}, err
		}
		res.Adopted = true
	}
	if _, err := inspectSQLite(ctx, tmp); err != nil {
		return Result{}, err
	}

	if _, err := os.Lstat(dst); err == nil {
		res.Kept = sqlite.FileName + PreRestoreInfix + now().UTC().Format("20060102T150405Z")
		// The -wal file can hold committed rows of the replaced
		// database; it moves with it, under SQLite's own naming.
		for _, suffix := range []string{"", "-wal", "-shm"} {
			err := os.Rename(dst+suffix, filepath.Join(dir, res.Kept+suffix))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return Result{}, err
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Result{}, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return Result{}, err
	}
	return res, syncDir(dir)
}

// CheckPostgres runs every restore check for a PostgreSQL dump without
// changing anything: the dashboard is not running on this state
// directory, the dump matches its sidecar, it is not newer than this
// release, it holds the configured schema and it belongs to this install
// unless accepted. The operator then runs pg_restore (see the procedure
// in the dashboard's backup command).
func CheckPostgres(ctx context.Context, o RestoreOptions) (Header, error) {
	release, err := statedir.LockExclusive(o.State)
	if err != nil {
		return Header{}, err
	}
	defer release()
	if err := checkRecord(o.State.Dir, EnginePostgres); err != nil {
		return Header{}, err
	}
	known, err := postgres.KnownVersion()
	if err != nil {
		return Header{}, err
	}
	h, err := check(ctx, o, EnginePostgres, known)
	if err != nil {
		return Header{}, err
	}
	schema := o.PostgresSchema
	if schema == "" {
		schema = postgres.DefaultSchema
	}
	if h.PostgresSchema != schema {
		return Header{}, fmt.Errorf("%w: dump holds schema %q, the dashboard uses %q", ErrEngine, h.PostgresSchema, schema)
	}
	return h, nil
}

// checkRecord refuses a state directory whose store record names the
// other engine. A directory without a record has no database yet.
func checkRecord(dir, engine string) error {
	data, err := os.ReadFile(filepath.Join(dir, sqlite.RecordName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var r struct {
		Engine string `json:"engine"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("%s is not valid: %w", sqlite.RecordName, err)
	}
	if r.Engine != engine {
		return fmt.Errorf("%w: this state directory records engine %q", ErrEngine, r.Engine)
	}
	return nil
}

// adopt records installID in the restored copy, so this install opens it.
func adopt(ctx context.Context, path, installID string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=rw")
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE store_identity SET install_id = ? WHERE id = 1`, installID)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	return err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // the operator names the backup
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // in the state directory
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

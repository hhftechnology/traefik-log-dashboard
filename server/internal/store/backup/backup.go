// Package backup takes and checks backups of the dashboard's v4 state and
// restores them.
//
// A backup is one file and a JSON sidecar beside it, <file>.json, that
// records the format version, engine, schema version, install ID, time,
// size and SHA-256 of the file. The sidecar holds no path, URL or secret.
//
// SQLite backups are taken online with VACUUM INTO, which copies one
// consistent read snapshot while the dashboard keeps writing. PostgreSQL
// backups are made by the operator with pg_dump --format=custom (the
// dashboard does not ship pg_dump); Seal then writes their sidecar.
package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// FormatVersion is the sidecar format this build writes and reads.
const FormatVersion = 1

// Engine names, as the stores report them.
const (
	EngineSQLite   = "sqlite"
	EnginePostgres = "postgres"
)

// pgDumpMagic starts every pg_dump custom-format file.
var pgDumpMagic = []byte("PGDMP")

// Errors returned by this package; test them with errors.Is.
var (
	// ErrChecksum means the file is not the one its sidecar describes.
	ErrChecksum = errors.New("backup: file does not match its sidecar")
	// ErrSidecar means the sidecar is missing or not valid.
	ErrSidecar = errors.New("backup: sidecar is missing or not valid")
	// ErrNewerSchema means the backup was made by a newer release.
	ErrNewerSchema = errors.New("backup: schema is newer than this release")
	// ErrOtherInstall means the backup belongs to another install.
	ErrOtherInstall = errors.New("backup: made by another install")
	// ErrEngine means the backup was made by the other engine.
	ErrEngine = errors.New("backup: made by another engine")
	// ErrExists means the output file or its sidecar already exists.
	ErrExists = errors.New("backup: output already exists")
	// ErrDamaged means the backup copy failed its integrity check.
	ErrDamaged = errors.New("backup: integrity check failed")
)

// Header is the sidecar's content.
type Header struct {
	FormatVersion int       `json:"format_version"`
	Engine        string    `json:"engine"`
	SchemaVersion int       `json:"schema_version"`
	InstallID     string    `json:"install_id"`
	CreatedAt     time.Time `json:"created_at"`
	// File is the backup's base name, so a renamed pair is noticed.
	File string `json:"file"`
	Size int64  `json:"size"`
	// SHA256 is the hex SHA-256 of the whole file.
	SHA256 string `json:"sha256"`
	// PostgresSchema is the schema a PostgreSQL dump holds.
	PostgresSchema string `json:"postgres_schema,omitempty"`
}

// SidecarPath is where the sidecar of file lives.
func SidecarPath(file string) string { return file + ".json" }

// SQLite backs up the SQLite database in the state directory dir to out,
// while the dashboard may be running. It refuses to overwrite out or its
// sidecar. The copy is written to a temp file beside out, checked, synced
// and renamed into place; the sidecar is written last.
func SQLite(ctx context.Context, dir, out string, now func() time.Time) (Header, error) {
	if now == nil {
		now = time.Now
	}
	if err := refuseExisting(out); err != nil {
		return Header{}, err
	}
	src := filepath.Join(dir, sqlite.FileName)
	if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
		return Header{}, fmt.Errorf("%w: no SQLite database in the state directory", store.ErrUnavailable)
	}
	tmp, err := tempPath(out)
	if err != nil {
		return Header{}, err
	}
	defer func() { _ = os.Remove(tmp) }()

	db, err := sql.Open("sqlite", sourceDSN(src))
	if err != nil {
		return Header{}, fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	}
	// VACUUM INTO reads inside one transaction, so the copy is one
	// consistent snapshot; under WAL it does not block the writer.
	_, err = db.ExecContext(ctx, `VACUUM INTO ?`, tmp)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Header{}, fmt.Errorf("%w: copy: %v", store.ErrUnavailable, err)
	}
	h, err := inspectSQLite(ctx, tmp)
	if err != nil {
		return Header{}, err
	}
	if err := syncFile(tmp); err != nil {
		return Header{}, err
	}
	h.FormatVersion = FormatVersion
	h.Engine = EngineSQLite
	h.CreatedAt = now().UTC().Truncate(time.Second)
	h.File = filepath.Base(out)
	if h.Size, h.SHA256, err = hashFile(tmp); err != nil {
		return Header{}, err
	}
	if err := os.Rename(tmp, out); err != nil {
		return Header{}, err
	}
	if err := writeSidecar(out, h); err != nil {
		return Header{}, err
	}
	return h, syncDir(filepath.Dir(out))
}

// Seal writes the sidecar for a pg_dump custom-format file the operator
// has just made from the database s is connected to. Run it right after
// pg_dump, before the dashboard is upgraded.
func Seal(ctx context.Context, s *postgres.Store, file string, now func() time.Time) (Header, error) {
	if now == nil {
		now = time.Now
	}
	if _, err := os.Lstat(SidecarPath(file)); err == nil {
		return Header{}, fmt.Errorf("%w: %s", ErrExists, filepath.Base(SidecarPath(file)))
	}
	if err := checkMagic(file); err != nil {
		return Header{}, err
	}
	id, v, err := s.Identity(ctx)
	if err != nil {
		return Header{}, err
	}
	h := Header{
		FormatVersion:  FormatVersion,
		Engine:         EnginePostgres,
		SchemaVersion:  v,
		InstallID:      id,
		CreatedAt:      now().UTC().Truncate(time.Second),
		File:           filepath.Base(file),
		PostgresSchema: s.Schema(),
	}
	if h.Size, h.SHA256, err = hashFile(file); err != nil {
		return Header{}, err
	}
	if err := writeSidecar(file, h); err != nil {
		return Header{}, err
	}
	return h, syncDir(filepath.Dir(file))
}

// Verify reads file's sidecar and checks that the file is the one it
// describes: same name, size and SHA-256, and for SQLite a database that
// passes its integrity check and records the same identity.
func Verify(ctx context.Context, file string) (Header, error) {
	data, err := os.ReadFile(SidecarPath(file))
	if err != nil {
		return Header{}, fmt.Errorf("%w: %v", ErrSidecar, errors.Unwrap(err))
	}
	var h Header
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return Header{}, fmt.Errorf("%w: %v", ErrSidecar, err)
	}
	switch {
	case h.FormatVersion < 1 || h.FormatVersion > FormatVersion:
		return Header{}, fmt.Errorf("%w: format_version %d, this release reads %d", ErrSidecar, h.FormatVersion, FormatVersion)
	case h.Engine != EngineSQLite && h.Engine != EnginePostgres:
		return Header{}, fmt.Errorf("%w: engine %q", ErrSidecar, h.Engine)
	case len(h.SHA256) != 64 || h.InstallID == "" || h.SchemaVersion < 1:
		return Header{}, fmt.Errorf("%w: required fields missing", ErrSidecar)
	case h.File != filepath.Base(file):
		return Header{}, fmt.Errorf("%w: sidecar names %s", ErrChecksum, h.File)
	}
	size, sum, err := hashFile(file)
	if err != nil {
		return Header{}, err
	}
	if size != h.Size || sum != h.SHA256 {
		return Header{}, fmt.Errorf("%w: size or SHA-256 differs", ErrChecksum)
	}
	if h.Engine == EnginePostgres {
		return h, checkMagic(file)
	}
	got, err := inspectSQLite(ctx, file)
	if err != nil {
		return Header{}, err
	}
	if got.InstallID != h.InstallID || got.SchemaVersion != h.SchemaVersion {
		return Header{}, fmt.Errorf("%w: database identity differs from the sidecar", ErrChecksum)
	}
	return h, nil
}

// inspectSQLite runs the integrity and foreign key checks on a database
// file and returns its install ID and schema version.
func inspectSQLite(ctx context.Context, path string) (Header, error) {
	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		return Header{}, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	defer func() { _ = db.Close() }()
	var ok string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		return Header{}, fmt.Errorf("%w: integrity_check: %s %v", ErrDamaged, ok, err)
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return Header{}, fmt.Errorf("%w: foreign_key_check: %v", ErrDamaged, err)
	}
	bad := rows.Next()
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || bad {
		return Header{}, fmt.Errorf("%w: foreign_key_check found broken references %v", ErrDamaged, err)
	}
	var h Header
	err = db.QueryRowContext(ctx, `SELECT (SELECT install_id FROM store_identity WHERE id = 1),
		(SELECT COALESCE(MAX(version), 0) FROM schema_migrations)`).Scan(&h.InstallID, &h.SchemaVersion)
	if err != nil {
		return Header{}, fmt.Errorf("%w: not a dashboard database: %v", ErrDamaged, err)
	}
	return h, nil
}

// sourceDSN opens a live database for VACUUM INTO, which writes only the
// new file.
func sourceDSN(path string) string {
	return "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
}

func readOnlyDSN(path string) string {
	return "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
}

func checkMagic(file string) error {
	f, err := os.Open(file) //nolint:gosec // the operator names the file
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, len(pgDumpMagic))
	if _, err := io.ReadFull(f, b); err != nil || !bytes.Equal(b, pgDumpMagic) {
		return fmt.Errorf("%w: not a pg_dump custom-format file", ErrDamaged)
	}
	return nil
}

func refuseExisting(out string) error {
	for _, p := range []string{out, SidecarPath(out)} {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%w: %s", ErrExists, filepath.Base(p))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// tempPath names a file beside out that does not exist yet.
func tempPath(out string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(out), "."+filepath.Base(out)+".tmp-"+hex.EncodeToString(b[:])), nil
}

func hashFile(path string) (int64, string, error) {
	f, err := os.Open(path) //nolint:gosec // a backup file the operator names
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func writeSidecar(file string, h Header) error {
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(SidecarPath(file), append(data, '\n'))
}

// writeAtomic writes data through a synced temp file and rename.
func writeAtomic(path string, data []byte) error {
	tmp, err := tempPath(path)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // beside the operator's file
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // our own temp file
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // the backup's own directory
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

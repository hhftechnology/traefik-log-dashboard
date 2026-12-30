// Package sqlite is the default store engine: one SQLite database in the
// dashboard's v4 state directory, opened with WAL, foreign keys, a busy
// timeout and full sync, one writer connection and a bounded reader pool.
//
// It never opens anything outside that directory, never replaces a
// database that belongs to another install and never falls back to a new
// or in-memory database when opening fails.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	sqlite3 "modernc.org/sqlite"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

const (
	// FileName is the database file inside the state directory.
	FileName = "dashboard.db"
	// RecordName is written once the database exists, so a database that
	// later goes missing is reported instead of silently recreated.
	RecordName = "store.json"
	engine     = "sqlite"
	timeLayout = "2006-01-02T15:04:05.000000Z"

	defaultBusyTimeout = 5 * time.Second
	defaultReaders     = 4
	busyRetries        = 5
)

// Options says where the database lives and whose it is.
type Options struct {
	// Dir is the v4 state directory from statedir.
	Dir string
	// InstallID is the install ID from the state directory's marker.
	InstallID string
	// BusyTimeout is how long a statement waits on a lock. Zero means 5s.
	BusyTimeout time.Duration
	// MaxReaders bounds the reader pool. Zero means 4.
	MaxReaders int
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
}

// Store is an open SQLite store.
type Store struct {
	w, r   *sql.DB
	now    func() time.Time
	health store.WriteHealth
}

var _ store.Store = (*Store)(nil)

type record struct {
	Engine    string    `json:"engine"`
	InstallID string    `json:"install_id"`
	CreatedAt time.Time `json:"created_at"`
}

// Open opens <Dir>/dashboard.db, creating it only when the directory has
// never recorded one, checks its identity and applies pending migrations.
func Open(ctx context.Context, o Options) (*Store, error) {
	if o.Dir == "" || o.InstallID == "" {
		return nil, fmt.Errorf("%w: state directory and install ID are required", store.ErrUnavailable)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	path := filepath.Join(o.Dir, FileName)
	recPath := filepath.Join(o.Dir, RecordName)

	rec, err := readRecord(recPath)
	if err != nil {
		return nil, err
	}
	if rec != nil && rec.InstallID != o.InstallID {
		return nil, fmt.Errorf("%w: %s names install %s", store.ErrIdentityMismatch, RecordName, rec.InstallID)
	}
	fi, err := os.Lstat(path)
	switch {
	case err == nil && !fi.Mode().IsRegular():
		return nil, fmt.Errorf("%w: %s is not a regular file", store.ErrUnavailable, FileName)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	case err != nil && rec != nil:
		return nil, fmt.Errorf("%w: %s is missing but %s records it; restore it from a backup", store.ErrUnavailable, FileName, RecordName)
	}
	mode := "rw"
	if err != nil {
		mode = "rwc"
	}

	busy := o.BusyTimeout
	if busy <= 0 {
		busy = defaultBusyTimeout
	}
	w, err := sql.Open("sqlite", dsn(path, mode, busy, false))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", store.ErrUnavailable, err)
	}
	w.SetMaxOpenConns(1)
	s := &Store{w: w, now: func() time.Time { return now().UTC() }}
	if err := s.init(ctx, o.InstallID); err != nil {
		_ = w.Close()
		return nil, err
	}
	if rec == nil {
		if err := writeRecord(o.Dir, record{Engine: engine, InstallID: o.InstallID, CreatedAt: s.now()}); err != nil {
			_ = w.Close()
			return nil, fmt.Errorf("%w: write %s: %v", store.ErrUnavailable, RecordName, err)
		}
	}
	readers := o.MaxReaders
	if readers <= 0 {
		readers = defaultReaders
	}
	s.r, err = sql.Open("sqlite", dsn(path, "rw", busy, true))
	if err == nil {
		s.r.SetMaxOpenConns(readers)
		err = s.r.PingContext(ctx)
	}
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("%w: %v", unavailableCause(err), err)
	}
	return s, nil
}

// dsn builds the connection string. Every connection gets the same
// pragmas; write transactions start with BEGIN IMMEDIATE.
func dsn(path, mode string, busy time.Duration, readOnly bool) string {
	q := url.Values{}
	q.Set("mode", mode)
	q.Set("_txlock", "immediate")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busy.Milliseconds()))
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(FULL)")
	if readOnly {
		q.Add("_pragma", "query_only(1)")
	}
	return "file:" + path + "?" + q.Encode()
}

// init checks the identity, then migrates. A database that belongs to
// another install is refused before any migration touches it.
func (s *Store) init(ctx context.Context, installID string) error {
	if err := s.w.PingContext(ctx); err != nil {
		return fmt.Errorf("%w: %v", unavailableCause(err), err)
	}
	var have string
	err := s.w.QueryRowContext(ctx, `SELECT install_id FROM store_identity WHERE id = 1`).Scan(&have)
	switch {
	case err == nil && have != installID:
		return fmt.Errorf("%w: database belongs to install %s", store.ErrIdentityMismatch, have)
	case err != nil && !errors.Is(err, sql.ErrNoRows) && !isNoTable(err):
		return fmt.Errorf("%w: read identity: %v", unavailableCause(err), err)
	}
	return s.migrate(ctx, installID)
}

func readRecord(path string) (*record, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", store.ErrUnavailable, RecordName, err)
	}
	var r record
	if err := json.Unmarshal(data, &r); err != nil || r.InstallID == "" {
		return nil, fmt.Errorf("%w: %s is not valid and was left as it is", store.ErrUnavailable, RecordName)
	}
	if r.Engine != engine {
		return nil, fmt.Errorf("%w: %s records engine %q, not %q", store.ErrUnavailable, RecordName, r.Engine, engine)
	}
	return &r, nil
}

// writeRecord writes the record through a synced temp file and rename.
func writeRecord(dir string, r record) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, RecordName+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, RecordName))
	}
	if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// Engine returns "sqlite".
func (s *Store) Engine() string { return engine }

// Ping checks both pools, and fails while writes are failing for lack of
// space or another resource (see store.WriteHealth).
func (s *Store) Ping(ctx context.Context) error {
	if err := s.health.Err(); err != nil {
		return err
	}
	if err := s.w.PingContext(ctx); err != nil {
		return mapErr(err)
	}
	return mapErr(s.r.PingContext(ctx))
}

// Close closes both pools.
func (s *Store) Close() error {
	var err error
	if s.r != nil {
		err = s.r.Close()
	}
	return errors.Join(err, s.w.Close())
}

func (s *Store) Agents() store.Agents                   { return agents{s} }
func (s *Store) Selection() store.Selection             { return selection{s} }
func (s *Store) Destinations() store.Destinations       { return destinations{s} }
func (s *Store) AlertRules() store.AlertRules           { return rules{s} }
func (s *Store) DeliveryHistory() store.DeliveryHistory { return history{s} }
func (s *Store) ThresholdState() store.ThresholdState   { return thresholds{s} }
func (s *Store) Snapshots() store.Snapshots             { return snapshots{s} }
func (s *Store) Settings() store.Settings               { return settings{s} }

// write runs fn in one write transaction and retries it, with a short
// growing pause, while the database reports it is busy. A write that fails
// for lack of a resource makes readiness fail until a write succeeds.
func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	err := s.writeRetrying(ctx, fn)
	switch {
	case err == nil:
		s.health.Succeeded()
	case isResource(err):
		s.health.Failed(err)
	}
	return mapErr(err)
}

func (s *Store) writeRetrying(ctx context.Context, fn func(*sql.Tx) error) error {
	var err error
	for attempt := range busyRetries {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(10<<attempt) * time.Millisecond):
			}
		}
		err = s.tryWrite(ctx, fn)
		if !isBusy(err) {
			return err
		}
	}
	return err
}

func (s *Store) tryWrite(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	pending, audited := store.PendingAuditFrom(ctx)
	if audited {
		if err := s.insertAudit(ctx, tx, pending); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if audited {
		pending.Done()
	}
	return nil
}

// SQLite result codes this package acts on.
const (
	codeReadOnly   = 8
	codeIOErr      = 10
	codeCorrupt    = 11
	codeFull       = 13
	codeNotADB     = 26
	codeBusy       = 5
	codeLocked     = 6
	codeCheck      = 275
	codeForeignKey = 787
	codeNotNull    = 1299
	codePrimaryKey = 1555
	codeUnique     = 2067
)

func sqliteCode(err error) int {
	var e *sqlite3.Error
	if errors.As(err, &e) {
		return e.Code()
	}
	return 0
}

func isBusy(err error) bool {
	c := sqliteCode(err) & 0xff
	return c == codeBusy || c == codeLocked
}

// isResource reports a failure that no retry of the same write fixes: the
// disk is full, the file can't be read or written, or it is damaged.
func isResource(err error) bool {
	switch sqliteCode(err) & 0xff {
	case codeReadOnly, codeIOErr, codeCorrupt, codeFull:
		return true
	}
	return false
}

// unavailableCause names why the database can't be used, for the
// readiness report: a full disk, a damaged file or a read-only one, or
// store.ErrUnavailable for anything else.
func unavailableCause(err error) error {
	switch sqliteCode(err) & 0xff {
	case codeFull:
		return store.ErrDiskFull
	case codeCorrupt, codeNotADB:
		return store.ErrDamaged
	case codeReadOnly:
		return store.ErrReadOnly
	}
	return store.ErrUnavailable
}

func isNoTable(err error) bool {
	var e *sqlite3.Error
	return errors.As(err, &e) && e.Code() == 1 // SQLITE_ERROR: no such table
}

// mapErr turns driver errors into the contract's typed errors. Errors that
// already carry a typed error pass through.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	for _, t := range []error{store.ErrNotFound, store.ErrConflict, store.ErrInvalid, store.ErrImmutable,
		store.ErrIdentityMismatch, store.ErrSchemaTooNew, store.ErrUnavailable} {
		if errors.Is(err, t) {
			return err
		}
	}
	var typed error
	switch c := sqliteCode(err); {
	case errors.Is(err, sql.ErrNoRows):
		typed = store.ErrNotFound
	case c == codeForeignKey:
		typed = store.ErrNotFound
	case c == codePrimaryKey || c == codeUnique:
		typed = store.ErrConflict
	case c == codeCheck || c == codeNotNull:
		typed = store.ErrInvalid
	case isResource(err) || c&0xff == codeNotADB:
		typed = unavailableCause(err)
	case isBusy(err), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		typed = store.ErrUnavailable
	default:
		typed = store.ErrUnavailable
	}
	return fmt.Errorf("%w: %v", typed, err)
}

func fmtTime(t time.Time) string { return t.UTC().Truncate(time.Microsecond).Format(timeLayout) }

func fmtTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func parseTime(v string) (time.Time, error) { return time.Parse(timeLayout, v) }

func parseTimePtr(v sql.NullString) (*time.Time, error) {
	if !v.Valid {
		return nil, nil
	}
	t, err := parseTime(v.String)
	return &t, err
}

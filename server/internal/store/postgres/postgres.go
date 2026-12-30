// Package postgres is the optional store engine: the dashboard's state in
// one schema of a PostgreSQL database that the operator names explicitly.
//
// It never falls back to SQLite or to another database when PostgreSQL
// can't be reached, never initializes a database that belongs to another
// install, and never initializes an empty one once the state directory
// records that a database existed. Schema changes take a PostgreSQL
// advisory lock, so dashboards that start together take turns.
//
// Errors and log values never hold the connection URL or its password.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

const (
	// RecordName is written in the state directory once the database
	// holds this install's state. The SQLite engine uses the same name, so
	// a state directory can only ever belong to one engine.
	RecordName = "store.json"
	engine     = "postgres"

	// DefaultSchema holds every object when Options.Schema is empty.
	DefaultSchema = "public"
	// DefaultSSLMode is the transport security used when the URL and
	// PGSSLMODE leave it out.
	DefaultSSLMode = "verify-full"

	defaultMaxConns         = 10
	defaultConnectTimeout   = 10 * time.Second
	defaultStatementTimeout = 30 * time.Second
	defaultStartupTimeout   = 60 * time.Second
	maxBackoff              = 5 * time.Second
	writeRetries            = 5

	// lockClass is the first key of the advisory lock that serializes
	// schema changes; the second is the schema name's hash, so installs in
	// different schemas of one database don't wait on each other.
	lockClass int32 = 0x544c4434 // "TLD4"
)

// ConfigError is a connection URL or setting that can't be used. Its text
// never holds the URL.
type ConfigError struct{ Reason string }

func (e *ConfigError) Error() string { return "postgres: " + e.Reason }

// Options configures Open.
type Options struct {
	// URL is the connection URL or keyword/value string. It is a
	// credential: never log it.
	URL string
	// Schema holds every table. Empty means "public". It is created when
	// missing.
	Schema string
	// MaxConns bounds the pool. Zero means 10.
	MaxConns int32
	// ConnectTimeout bounds one connection attempt. Zero means 10s.
	ConnectTimeout time.Duration
	// StatementTimeout bounds one statement on the server. Zero means 30s.
	StatementTimeout time.Duration
	// StartupTimeout bounds how long Open keeps retrying an unreachable
	// database before it gives up with ErrUnavailable. Zero means 60s.
	StartupTimeout time.Duration
	// Dir is the v4 state directory from statedir.
	Dir string
	// InstallID is the install ID from the state directory's marker.
	InstallID string
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
	// Getenv reads PGSSLMODE. Nil means os.Getenv. pgx reads the other
	// PG* variables itself.
	Getenv func(string) string
}

// Store is an open PostgreSQL store.
type Store struct {
	pool    *pgxpool.Pool
	now     func() time.Time
	sslMode string
	schema  string
	health  store.WriteHealth
}

var _ store.Store = (*Store)(nil)

type record struct {
	Engine    string    `json:"engine"`
	InstallID string    `json:"install_id"`
	Schema    string    `json:"schema,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

var schemaName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// ValidSchema reports whether name can be used as the schema: lower-case
// letters, digits and underscores, not starting with a digit or "pg_".
func ValidSchema(name string) bool {
	return schemaName.MatchString(name) && !strings.HasPrefix(name, "pg_")
}

// Open connects, checks the database's identity and applies pending
// migrations. While the database can't be reached it retries with a
// growing pause until StartupTimeout, then returns ErrUnavailable.
func Open(ctx context.Context, o Options) (*Store, error) {
	if o.Dir == "" || o.InstallID == "" {
		return nil, fmt.Errorf("%w: state directory and install ID are required", store.ErrUnavailable)
	}
	if o.Schema == "" {
		o.Schema = DefaultSchema
	}
	if !ValidSchema(o.Schema) {
		return nil, &ConfigError{Reason: fmt.Sprintf("schema %q: want lower-case letters, digits and underscores, not starting with a digit or pg_", o.Schema)}
	}
	cfg, mode, err := poolConfig(o)
	if err != nil {
		return nil, err
	}
	rec, err := readRecord(filepath.Join(o.Dir, RecordName))
	if err != nil {
		return nil, err
	}
	if rec != nil && rec.InstallID != o.InstallID {
		return nil, fmt.Errorf("%w: %s names install %s", store.ErrIdentityMismatch, RecordName, rec.InstallID)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, &ConfigError{Reason: "the connection settings can't be used"}
	}
	s := &Store{pool: pool, now: func() time.Time { return now().UTC() }, sslMode: mode, schema: o.Schema}
	startup := o.StartupTimeout
	if startup <= 0 {
		startup = defaultStartupTimeout
	}
	if err := s.waitReachable(ctx, startup); err != nil {
		pool.Close()
		return nil, err
	}
	if err := s.init(ctx, o.InstallID, rec != nil); err != nil {
		pool.Close()
		return nil, err
	}
	if rec == nil {
		if err := writeRecord(o.Dir, record{Engine: engine, InstallID: o.InstallID, Schema: o.Schema, CreatedAt: s.now()}); err != nil {
			pool.Close()
			return nil, fmt.Errorf("%w: write %s: %v", store.ErrUnavailable, RecordName, err)
		}
	}
	return s, nil
}

// poolConfig parses the URL, applies the transport security default and
// the pool, timeout and schema settings.
func poolConfig(o Options) (*pgxpool.Config, string, error) {
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	raw := strings.TrimSpace(o.URL)
	if raw == "" {
		return nil, "", &ConfigError{Reason: "no connection URL is set"}
	}
	// The mode the URL states wins, then PGSSLMODE, then verify-full. It is
	// always written into the URL, so the mode reported is the one used.
	mode, stated := statedSSLMode(raw)
	if !stated {
		mode = strings.TrimSpace(getenv("PGSSLMODE"))
		if mode == "" {
			mode = DefaultSSLMode
		}
		raw = withSSLMode(raw, mode)
	}
	cfg, err := pgxpool.ParseConfig(raw)
	if err != nil {
		// pgx's parse errors can quote the URL, so only the kind of
		// problem is reported.
		return nil, "", &ConfigError{Reason: "the connection URL can't be parsed"}
	}
	maxConns := o.MaxConns
	if maxConns <= 0 {
		maxConns = defaultMaxConns
	}
	cfg.MaxConns = maxConns
	connect := o.ConnectTimeout
	if connect <= 0 {
		connect = defaultConnectTimeout
	}
	cfg.ConnConfig.ConnectTimeout = connect
	statement := o.StatementTimeout
	if statement <= 0 {
		statement = defaultStatementTimeout
	}
	rp := cfg.ConnConfig.RuntimeParams
	rp["search_path"] = pgx.Identifier{o.Schema}.Sanitize()
	rp["statement_timeout"] = fmt.Sprint(statement.Milliseconds())
	rp["timezone"] = "UTC"
	if rp["application_name"] == "" {
		rp["application_name"] = "traefik-log-dashboard"
	}
	cfg.HealthCheckPeriod = 15 * time.Second
	return cfg, mode, nil
}

var keywordSSLMode = regexp.MustCompile(`(?:^|\s)sslmode\s*=\s*'?([A-Za-z-]*)`)

// statedSSLMode reports the sslmode the URL names, if any. A URL's
// ssl=true counts as require, as pgx reads it.
func statedSSLMode(raw string) (string, bool) {
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		q := u.Query()
		if v := q.Get("sslmode"); v != "" {
			return v, true
		}
		if strings.EqualFold(q.Get("ssl"), "true") {
			return "require", true
		}
		return "", false
	}
	if m := keywordSSLMode.FindStringSubmatch(raw); m != nil {
		return m[1], true
	}
	return "", false
}

func withSSLMode(raw, mode string) string {
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		sep := "?"
		if strings.Contains(raw, "?") {
			sep = "&"
		}
		if i := strings.Index(raw, "#"); i >= 0 {
			return raw[:i] + sep + "sslmode=" + mode + raw[i:]
		}
		return raw + sep + "sslmode=" + mode
	}
	return raw + " sslmode=" + mode
}

// waitReachable pings until the database answers, retrying connection
// failures with a growing pause until the deadline. A refusal from the
// server itself, such as a wrong password, is not retried.
func (s *Store) waitReachable(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	pause := 250 * time.Millisecond
	for {
		err := s.pool.Ping(ctx)
		if err == nil {
			return nil
		}
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code != "57P03" { // cannot_connect_now: still starting
			return mapErr(err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: the database did not answer within %s: %s", store.ErrUnavailable, limit, describe(err))
		case <-time.After(pause):
		}
		pause = min(pause*2, maxBackoff)
	}
}

// init takes the schema lock, checks the identity and migrates. A database
// that belongs to another install is refused before anything changes it.
func (s *Store) init(ctx context.Context, installID string, recorded bool) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, hashtext($2))`, lockClass, s.schema); err != nil {
		return mapErr(err)
	}
	defer func() {
		// A fresh context: the lock must go even when ctx has ended. If
		// the unlock fails the connection is dropped, which frees it.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock($1, hashtext($2))`, lockClass, s.schema); err != nil {
			_ = conn.Conn().Close(uctx)
		}
	}()
	have, err := s.identity(ctx, conn)
	if err != nil {
		return err
	}
	switch {
	case have != "" && have != installID:
		return fmt.Errorf("%w: database belongs to install %s", store.ErrIdentityMismatch, have)
	case have == "" && recorded:
		return fmt.Errorf("%w: schema %s holds no dashboard state but %s records it; restore the database from a backup or point the URL at the right one",
			store.ErrUnavailable, s.schema, RecordName)
	}
	return s.migrate(ctx, conn, installID)
}

// identity returns the recorded install ID, or "" when the schema has no
// store yet.
func (s *Store) identity(ctx context.Context, conn *pgxpool.Conn) (string, error) {
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass(format('%I.store_identity', $1::text)) IS NOT NULL`, s.schema).Scan(&exists); err != nil {
		return "", mapErr(err)
	}
	if !exists {
		return "", nil
	}
	var have string
	err := conn.QueryRow(ctx, `SELECT install_id FROM store_identity WHERE id = 1`).Scan(&have)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: read identity: %s", store.ErrUnavailable, describe(err))
	}
	return have, nil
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
		return nil, fmt.Errorf("%w: %s records engine %q, not %q; this state directory's data is in the other engine, and v4 does not move it between engines",
			store.ErrUnavailable, RecordName, r.Engine, engine)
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

// Engine returns "postgres".
func (s *Store) Engine() string { return engine }

// SSLMode is the transport security in effect, for the start log.
func (s *Store) SSLMode() string { return s.sslMode }

// Schema is the schema that holds the tables.
func (s *Store) Schema() string { return s.schema }

// Ping checks that the database answers, and fails while writes are
// failing for lack of space or another resource (see store.WriteHealth).
// The pool replaces broken connections, so Ping recovers once the
// database is back.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.health.Err(); err != nil {
		return err
	}
	return mapErr(s.pool.Ping(ctx))
}

// Close closes the pool.
func (s *Store) Close() error {
	s.pool.Close()
	return nil
}

func (s *Store) Agents() store.Agents                   { return agents{s} }
func (s *Store) Selection() store.Selection             { return selection{s} }
func (s *Store) Destinations() store.Destinations       { return destinations{s} }
func (s *Store) AlertRules() store.AlertRules           { return rules{s} }
func (s *Store) DeliveryHistory() store.DeliveryHistory { return history{s} }
func (s *Store) ThresholdState() store.ThresholdState   { return thresholds{s} }
func (s *Store) Snapshots() store.Snapshots             { return snapshots{s} }
func (s *Store) Settings() store.Settings               { return settings{s} }

// write runs fn in one transaction and retries it, with a short growing
// pause, when PostgreSQL reports a serialization failure or deadlock. A
// write that fails for lack of a resource makes readiness fail until a
// write succeeds.
func (s *Store) write(ctx context.Context, fn func(pgx.Tx) error) error {
	err := s.writeRetrying(ctx, fn)
	switch {
	case err == nil:
		s.health.Succeeded()
	case isResource(err):
		s.health.Failed(err)
	}
	return mapErr(err)
}

func (s *Store) writeRetrying(ctx context.Context, fn func(pgx.Tx) error) error {
	var err error
	for attempt := range writeRetries {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(10<<attempt) * time.Millisecond):
			}
		}
		pending, audited := store.PendingAuditFrom(ctx)
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := fn(tx); err != nil {
				return err
			}
			if audited {
				return s.insertAudit(ctx, tx, pending)
			}
			return nil
		})
		if err == nil && audited {
			pending.Done()
		}
		if !retryable(err) {
			return err
		}
	}
	return err
}

// isResource reports a failure that no retry of the same write fixes: the
// disk is full (53100), memory ran out (53200), a system or I/O error
// (class 58), or the database only accepts reads (25006).
func isResource(err error) bool {
	c := pgCode(err)
	return c == "53100" || c == "53200" || c == "25006" || strings.HasPrefix(c, "58")
}

func pgCode(err error) string {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func retryable(err error) bool {
	c := pgCode(err)
	return c == "40001" || c == "40P01"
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
	switch c := pgCode(err); {
	case errors.Is(err, pgx.ErrNoRows):
		typed = store.ErrNotFound
	case c == "23503": // foreign_key_violation
		typed = store.ErrNotFound
	case c == "23505": // unique_violation
		typed = store.ErrConflict
	case c == "23514" || c == "23502" || c == "22001": // check, not null, value too long
		typed = store.ErrInvalid
	case c == "53100": // disk_full
		typed = store.ErrDiskFull
	case c == "25006": // read_only_sql_transaction
		typed = store.ErrReadOnly
	default:
		typed = store.ErrUnavailable
	}
	return fmt.Errorf("%w: %s", typed, describe(err))
}

// describe returns err's text without the user and database names that
// pgx puts in front of connection errors. pgx never includes the password.
func describe(err error) string {
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		if inner := errors.Unwrap(ce); inner != nil {
			return "connect: " + inner.Error()
		}
		return "connect failed"
	}
	return err.Error()
}

func utc(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := utc(*t)
	return &v
}

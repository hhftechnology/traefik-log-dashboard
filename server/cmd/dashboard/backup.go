package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/backup"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storeopen"
)

const backupUsage = `usage:
  dashboard backup --out FILE       copy the SQLite store to FILE while the dashboard runs
  dashboard backup --seal FILE      write the sidecar for a pg_dump file (PostgreSQL)
  dashboard backup --verify FILE    check FILE against its sidecar
  dashboard restore --in FILE [--accept-other-install]
                                    restore FILE with the dashboard stopped
Settings come from the same environment as the server.`

// pgDumpSteps is the PostgreSQL backup procedure. The image has no
// pg_dump; the operator runs one of the server's major version or newer.
const pgDumpSteps = `PostgreSQL backups are made with pg_dump, which the dashboard image does not include.
Run it with a PostgreSQL client of the server's major version or newer, then seal the file:
  pg_dump --format=custom --schema=%s --file=FILE "$DATABASE_URL"
  dashboard backup --seal FILE
Keep FILE and FILE.json together.
`

// runCommand runs the backup, restore or admin subcommand named in args. ok is
// false when args name no subcommand and the server should start.
func runCommand(args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "backup", "restore", "admin":
	case "help", "-h", "--help":
		_, _ = fmt.Fprintln(stdout, backupUsage)
		_, _ = fmt.Fprintln(stdout, adminUsage)
		return 0, true
	default:
		return 0, false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load(lookup)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2, true
	}
	switch args[0] {
	case "backup":
		return runBackup(ctx, cfg, args[1:], stdout, stderr), true
	case "admin":
		return runAdmin(ctx, cfg, args[1:], stdout, stderr), true
	}
	return runRestore(ctx, cfg, args[1:], stdout, stderr), true
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("dashboard "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprintln(stderr, backupUsage) }
	return fs
}

func runBackup(ctx context.Context, cfg config.Config, args []string, stdout, stderr io.Writer) int {
	fs := newFlags("backup", stderr)
	out := fs.String("out", "", "write a SQLite backup to this file")
	seal := fs.String("seal", "", "write the sidecar for this pg_dump file")
	verify := fs.String("verify", "", "check this backup against its sidecar")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || countSet(*out, *seal, *verify) != 1 {
		fs.Usage()
		return 2
	}
	if *verify != "" {
		h, err := backup.Verify(ctx, *verify)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "backup does not verify:", err)
			return 1
		}
		printHeader(stdout, "verified", h)
		return 0
	}

	st, code := inspectState(cfg, stderr)
	if st == nil {
		return code
	}
	engine := cfg.Store().Engine
	switch {
	case *out != "" && engine == config.StorePostgres:
		_, _ = fmt.Fprintf(stderr, pgDumpSteps, cfg.Store().Schema)
		return 2
	case *seal != "" && engine != config.StorePostgres:
		_, _ = fmt.Fprintln(stderr, "--seal is for PostgreSQL dumps; this dashboard uses SQLite: use --out")
		return 2
	case *out != "":
		if code := refuseLegacyPath(cfg, *out, stderr); code != 0 {
			return code
		}
		h, err := backup.SQLite(ctx, st.Dir, *out, nil)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "backup failed:", err)
			return 1
		}
		printHeader(stdout, "backup written", h)
		return 0
	default:
		s, _, err := storeopen.Open(ctx, cfg.Store(), st.Dir, st.Marker.InstallID)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "store can't be opened:", store.PublicMessage(err))
			return 1
		}
		defer func() { _ = s.Close() }()
		pg, ok := s.(*postgres.Store)
		if !ok {
			_, _ = fmt.Fprintln(stderr, "store is not PostgreSQL")
			return 2
		}
		h, err := backup.Seal(ctx, pg, *seal, nil)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "seal failed:", err)
			return 1
		}
		printHeader(stdout, "dump sealed", h)
		return 0
	}
}

func runRestore(ctx context.Context, cfg config.Config, args []string, stdout, stderr io.Writer) int {
	fs := newFlags("restore", stderr)
	in := fs.String("in", "", "the backup file to restore")
	accept := fs.Bool("accept-other-install", false, "adopt a backup made by another install")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *in == "" {
		fs.Usage()
		return 2
	}
	st, code := inspectState(cfg, stderr)
	if st == nil {
		return code
	}
	o := backup.RestoreOptions{State: st, In: *in, AcceptOtherInstall: *accept, PostgresSchema: cfg.Store().Schema}
	if cfg.Store().Engine == config.StorePostgres {
		h, err := backup.CheckPostgres(ctx, o)
		if err != nil {
			return restoreRefused(stderr, err)
		}
		printHeader(stdout, "checks passed", h)
		_, _ = fmt.Fprintf(stdout, "Keep the dashboard stopped. Take a pg_dump of the current database first if you may want it back, then run:\n"+
			"  pg_restore --clean --if-exists --no-owner --single-transaction -d \"$DATABASE_URL\" %s\n", *in)
		if h.InstallID != st.Marker.InstallID {
			_, _ = fmt.Fprintf(stdout, "The dump belongs to another install. After pg_restore, adopt it with:\n"+
				"  psql \"$DATABASE_URL\" -c \"UPDATE %s.store_identity SET install_id = '%s' WHERE id = 1\"\n", h.PostgresSchema, st.Marker.InstallID)
		}
		return 0
	}
	res, err := backup.RestoreSQLite(ctx, o)
	if err != nil {
		return restoreRefused(stderr, err)
	}
	printHeader(stdout, "restored", res.Header)
	if res.Adopted {
		_, _ = fmt.Fprintln(stdout, "The backup belonged to another install and now belongs to this one.")
	}
	if res.Kept != "" {
		_, _ = fmt.Fprintf(stdout, "The replaced database is kept as %s in the state directory; remove it once the restored state is checked.\n", res.Kept)
	}
	_, _ = fmt.Fprintln(stdout, "Start the dashboard; it migrates an older backup forward.")
	return 0
}

func restoreRefused(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintln(stderr, "restore refused:", err)
	if errors.Is(err, statedir.ErrInUse) {
		_, _ = fmt.Fprintln(stderr, "Stop the dashboard that uses this state directory, then run the restore again.")
	}
	return 1
}

// inspectState reads the state directory without creating or changing it.
func inspectState(cfg config.Config, stderr io.Writer) (*statedir.State, int) {
	st, err := statedir.Inspect(statedir.ForConfig(cfg))
	var ce *statedir.ConfigError
	switch {
	case errors.As(err, &ce):
		_, _ = fmt.Fprintln(stderr, "unsafe state directory:", err)
		return nil, 2
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "v4 state can't be used:", err)
		return nil, 1
	}
	return st, 0
}

// refuseLegacyPath keeps backups out of v3's own files: inside the v3
// data directory a backup must go under its v4 directory.
func refuseLegacyPath(cfg config.Config, out string, stderr io.Writer) int {
	in, err := statedir.WithinLegacy(cfg.DataDir(), filepath.Dir(out))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "backup path can't be used:", err)
		return 2
	}
	if in {
		_, _ = fmt.Fprintf(stderr, "backups are not written among v3 files; choose a directory outside %s or under %s\n",
			cfg.DataDir(), filepath.Join(cfg.DataDir(), "v4", "backups"))
		return 2
	}
	return 0
}

func printHeader(w io.Writer, what string, h backup.Header) {
	_, _ = fmt.Fprintf(w, "%s: engine %s, schema version %d, install %s, created %s, %d bytes, sha256 %s\n",
		what, h.Engine, h.SchemaVersion, h.InstallID, h.CreatedAt.Format("2006-01-02T15:04:05Z"), h.Size, h.SHA256)
}

func countSet(vals ...string) int {
	n := 0
	for _, v := range vals {
		if v != "" {
			n++
		}
	}
	return n
}

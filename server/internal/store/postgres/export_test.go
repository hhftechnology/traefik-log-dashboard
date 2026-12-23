package postgres

import (
	"io/fs"
	"testing"
)

// SetMigrationSource makes Open read migrations from fsys until the test
// ends. Tests that call it must not run in parallel.
func SetMigrationSource(t testing.TB, fsys fs.FS) {
	t.Helper()
	old := migrationSource
	migrationSource = fsys
	t.Cleanup(func() { migrationSource = old })
}

// Migrations is the release's own migration files.
var Migrations fs.FS = migrationFS

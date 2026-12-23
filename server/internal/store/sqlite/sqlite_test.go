package sqlite_test

import (
	"context"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

const installID = "0123456789abcdef0123456789abcdef"

func open(t *testing.T, dir, id string) (*sqlite.Store, error) {
	t.Helper()
	return sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: id})
}

func TestStoreContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		s, err := open(t, t.TempDir(), installID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	})
}

func TestRestartPreservesV4(t *testing.T) {
	dir := t.TempDir()
	storetest.RunRestart(t, func(t *testing.T) store.Store {
		s, err := open(t, dir, installID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

func TestSetupSurvivesRestartSQLite(t *testing.T) {
	dir := t.TempDir()
	storetest.RunSetupRestart(t, func(t *testing.T) store.Store {
		s, err := open(t, dir, installID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

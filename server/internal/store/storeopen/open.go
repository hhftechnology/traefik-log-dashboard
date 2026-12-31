// Package storeopen opens the store engine the configuration names. It is
// apart from package store because it imports both engines.
//
// The engine is chosen only by DASHBOARD_STORE. When the chosen engine
// can't be opened, Open returns the error; it never opens the other
// engine, or an empty database, in its place.
package storeopen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// ConfigError is a store setting that can't be used. The start should stop
// with it rather than wait for readiness. Its text never holds the URL.
type ConfigError struct{ Reason string }

func (e *ConfigError) Error() string { return "store configuration: " + e.Reason }

// Open opens the configured engine for the install in dir. attrs are
// key/value pairs for the start log; they never hold the URL.
func Open(ctx context.Context, s config.StoreSettings, dir, installID string) (st store.Store, attrs []any, err error) {
	switch s.Engine {
	case config.StoreSQLite, "":
		db, err := sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID})
		if err != nil {
			return nil, nil, err
		}
		return db, []any{"engine", db.Engine(), "path", filepath.Join(dir, sqlite.FileName)}, nil
	case config.StorePostgres:
		url, err := databaseURL(s)
		if err != nil {
			return nil, nil, err
		}
		db, err := postgres.Open(ctx, postgres.Options{
			URL:              url,
			Schema:           s.Schema,
			MaxConns:         s.MaxConns,
			ConnectTimeout:   s.ConnectTimeout,
			StatementTimeout: s.StatementTimeout,
			StartupTimeout:   s.StartupTimeout,
			Dir:              dir,
			InstallID:        installID,
		})
		var ce *postgres.ConfigError
		if errors.As(err, &ce) {
			return nil, nil, &ConfigError{Reason: ce.Error()}
		}
		if err != nil {
			return nil, nil, err
		}
		return db, []any{"engine", db.Engine(), "schema", db.Schema(), "sslmode", db.SSLMode(), "max_conns", s.MaxConns}, nil
	default:
		return nil, nil, &ConfigError{Reason: fmt.Sprintf("unknown engine %q", s.Engine)}
	}
}

// databaseURL returns the URL, read from DatabaseURLFile when that is set.
func databaseURL(s config.StoreSettings) (string, error) {
	if s.DatabaseURLFile == "" {
		return s.DatabaseURL, nil
	}
	data, err := os.ReadFile(s.DatabaseURLFile)
	if err != nil {
		// The path is the operator's own setting, not a credential.
		return "", &ConfigError{Reason: fmt.Sprintf("DASHBOARD_DATABASE_URL_FILE can't be read: %v", errors.Unwrap(err))}
	}
	url := strings.TrimSpace(string(data))
	if url == "" {
		return "", &ConfigError{Reason: "DASHBOARD_DATABASE_URL_FILE is empty"}
	}
	return url, nil
}

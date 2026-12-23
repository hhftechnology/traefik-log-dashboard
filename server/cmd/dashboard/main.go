// Command dashboard runs the Traefik Log Dashboard API server.
//
// It reads its settings from the environment (see server/README.md),
// prepares its own v4 state directory beside any v3 data, keeps every
// protected operation closed until the first administrator is created with
// the setup token (see internal/identity), serves until it
// gets SIGINT or SIGTERM, then drains in-flight requests within
// DASHBOARD_SHUTDOWN_TIMEOUT.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/app"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

func main() {
	os.Exit(run())
}

func run() int {
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		// The logger's level comes from the same settings, so a bad
		// configuration is reported as one plain line before any logging.
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	log := logging.New(os.Stdout, cfg.LogLevel())
	for _, w := range cfg.Warnings() {
		log.Warn(w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := app.New(cfg, log)
	if err != nil {
		log.Error("dashboard could not start", "err", err)
		return 1
	}
	// The state directory is prepared before any store is opened.
	st, err := openState(ctx, statedir.ForConfig(cfg), a.RegisterReadiness, log)
	if err != nil {
		log.Error("unsafe state directory", "err", err)
		return 2
	}
	if s := openStore(ctx, st, a.RegisterReadiness, log); s != nil {
		defer func() {
			if err := s.Close(); err != nil {
				log.Error("closing the store failed", "err", err)
			}
		}()
		svc, err := identity.NewSetup(ctx, identity.SetupOptions{
			StateDir:  st.Dir,
			TokenFile: cfg.SetupTokenFile(),
			Store:     s.Setup(),
			Logger:    log,
		})
		switch {
		case errors.Is(err, identity.ErrTokenFile):
			log.Error("setup token file cannot be used", "err", err)
			return 2
		case err != nil:
			// Without setup nothing protected is served; the API answers 503.
			log.Error("first-administrator setup is not ready", "err", err)
		default:
			a.UseSetup(svc)
		}
	}
	if err := a.Run(ctx); err != nil {
		log.Error("dashboard stopped with an error", "err", err)
		return 1
	}
	return 0
}

// openState prepares the v4 state directory and registers the "state"
// readiness check. A path that could reach v3 data or the agent's state is
// returned as an error and stops the start. Any other failure (read-only
// mount, full disk, unreadable marker) keeps the server up with readiness
// failing, so the problem shows in /api/v1/health/ready.
func openState(ctx context.Context, o statedir.Options, register func(string, httpapi.CheckFunc), log *slog.Logger) (*statedir.State, error) {
	st, err := statedir.Open(ctx, o)
	var ce *statedir.ConfigError
	if errors.As(err, &ce) {
		return nil, err
	}
	if err != nil {
		log.Error("v4 state is not ready", "err", err, "state_dir", o.Dir)
		msg := statedir.PublicMessage(err)
		register("state", func(context.Context) error { return errors.New(msg) })
		return nil, nil
	}
	register("state", func(context.Context) error { return nil })

	attrs := []any{
		"state_dir", st.Dir,
		"v3_data_dir", o.LegacyRoot,
		"install_id", st.Marker.InstallID,
		"legacy_detected", st.LegacyDetected(),
	}
	switch {
	case st.Created && st.LegacyDetected():
		log.Warn(statedir.NoticeText, append(attrs, "v3_files", st.LegacyFound)...)
	case st.Created:
		log.Info("v4 state created", attrs...)
	default:
		log.Info("v4 state reused", attrs...)
	}
	return st, nil
}

// openStore opens the SQLite store in the v4 state directory and registers
// the "store" readiness check. When the state directory is not ready or
// the store cannot be opened, readiness fails with a message that holds no
// path, and no other store is opened in its place.
func openStore(ctx context.Context, st *statedir.State, register func(string, httpapi.CheckFunc), log *slog.Logger) store.Store {
	if st == nil {
		register("store", func(context.Context) error { return errors.New("store: v4 state is not ready") })
		return nil
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		log.Error("store is not ready", "err", err, "engine", "sqlite")
		msg := store.PublicMessage(err)
		register("store", func(context.Context) error { return errors.New(msg) })
		return nil
	}
	register("store", func(ctx context.Context) error {
		if err := s.Ping(ctx); err != nil {
			return errors.New(store.PublicMessage(err))
		}
		return nil
	})
	log.Info("store opened", "engine", s.Engine(), "path", filepath.Join(st.Dir, sqlite.FileName))
	return s
}

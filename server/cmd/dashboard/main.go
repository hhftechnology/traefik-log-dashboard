// Command dashboard runs the Traefik Log Dashboard API server.
//
// It reads its settings from the environment (see server/README.md),
// prepares its own v4 state directory beside any v3 data, makes the agent
// registry's environment agents match the environment (see
// internal/agents), keeps every protected operation closed until the first
// administrator is created with the setup token and to callers without a
// signed-in session (see
// internal/identity and internal/session), serves until it
// gets SIGINT or SIGTERM, then drains in-flight requests within
// DASHBOARD_SHUTDOWN_TIMEOUT.
//
// "dashboard backup" and "dashboard restore" back up and restore the v4
// state instead of serving (see backup.go); "dashboard admin
// reset-password" recovers an account's password (see admin.go); "dashboard healthcheck" and
// "dashboard version" probe the running server and print the build (see
// subcommands.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/app"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storeopen"
)

func main() {
	if code, ok := runCommand(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	if len(os.Args) > 1 {
		os.Exit(subcommand(os.Args[1:], os.Stdout, os.Stderr))
	}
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
	// Agents come only from the environment or a user's action. A setting
	// that can't be used stops the start, before anything is opened.
	envAgents, err := agents.ParseEnv(os.Environ(), cfg.Agent())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	log := logging.New(os.Stdout, cfg.LogLevel())
	for _, w := range cfg.Warnings() {
		log.Warn(w)
	}
	if px := cfg.Proxy(); px.Trusted.Len() > 0 {
		log.Info("trusted proxies set", "ranges", px.Trusted.Len(), "forwarded_user_header", px.ForwardedUserHeader)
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
	if st != nil {
		// Held while the server runs, so a restore refuses to replace
		// the state under it.
		release, err := statedir.HoldService(ctx, st, 0)
		if err != nil {
			log.Error("v4 state is held by a restore", "err", err)
			msg := statedir.PublicMessage(err)
			a.RegisterReadiness("state_lock", func(context.Context) error { return errors.New(msg) })
			st = nil
		} else {
			defer release()
		}
	}
	if st != nil && cfg.Store().Engine == config.StoreSQLite {
		// One dashboard per SQLite state: a second container on the same
		// volume stays unready and says why, instead of running beside the
		// first (T21.4).
		release, err := statedir.HoldEngine(st)
		if err != nil {
			log.Error("v4 state is in use by another dashboard", "err", err)
			msg := err.Error()
			if !errors.Is(err, statedir.ErrEngineInUse) {
				msg = statedir.PublicMessage(err)
			}
			a.RegisterReadiness("state_lock", func(context.Context) error { return errors.New(msg) })
			st = nil
		} else {
			defer release()
		}
	}
	s, err := openStore(ctx, cfg.Store(), st, a.RegisterReadiness, log)
	if err != nil {
		log.Error("store settings can't be used", "err", err)
		return 2
	}
	if s != nil {
		defer func() {
			if err := s.Close(); err != nil {
				log.Error("closing the store failed", "err", err)
			}
		}()
		// The registry matches the environment before anything is served
		// or ingested.
		if _, err := agents.Sync(ctx, s.Agents(), envAgents, log); err != nil {
			log.Error("agent registry could not be synced", "err", err)
			if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrInvalid) {
				return 2
			}
			return 1
		}
		// Agents are checked in the background from now on; their health
		// is reported but never makes the server unready (#216).
		a.StartAgentHealth(s.Agents())
		// One hasher, so its bound on concurrent hashes covers setup,
		// sign-in and password changes together.
		hasher := identity.NewArgon2id()
		svc, err := identity.NewSetup(ctx, identity.SetupOptions{
			StateDir:  st.Dir,
			TokenFile: cfg.SetupTokenFile(),
			Store:     s.Setup(),
			Hasher:    hasher,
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
		// Every registered agent is ingested from start to shutdown, with
		// or without a browser open.
		// Summaries are written in each batch's transaction, and so is the
		// opt-in raw archive, after them.
		sinks := []ingest.Sink{a.SummarySink(s)}
		if archived, err := a.StartArchive(ctx, s, st.Dir); err != nil {
			// Without the archive, analytics and live viewing go on; its
			// operations answer 503.
			log.Error("raw archive is not ready", "err", err)
		} else {
			sinks = append(sinks, archived)
		}
		a.StartIngest(s.Ingest(), sinks...)
		a.UseSummaries(s)
		// Summaries older than the retention are pruned in short batches.
		a.StartPruning(s)
		a.UseAgents(s)
		// The settings payload carries the migration notice the web app
		// shows (T08.1); its dismissal is kept in the store.
		a.UseSettings(s, st.LegacyDetected(), st.LegacyDetectedAt())
		key := loadSecretKey(ctx, cfg.SecretKeyFile(), st.Dir, s, a.RegisterReadiness, log)
		// Alert rules are evaluated on the server from the summaries, with
		// or without a browser open; one process at a time holds the lease.
		// The secret key seals notification destination secrets.
		var secrets delivery.Secrets
		if key != nil {
			secrets = key
		}
		a.StartAlerts(s, secrets)
		// The agent operations the dashboard forwards (T11.5) read each
		// agent's address and token from the registry.
		a.UseAgentOps(s.Agents())
		// Audit events older than the retention are pruned too.
		a.StartAuditLog(s)
		accounts, err := identity.NewService(identity.ServiceOptions{
			Store: s, Session: sessionOptions(cfg), Hasher: hasher, Logger: log, Key: key,
			AgentKnown:    agentKnown(cfg, s),
			ForwardedUser: proxyheaders.ForwardedUser{Header: cfg.Proxy().ForwardedUserHeader, Trusted: cfg.Proxy().Trusted},
		})
		if err != nil {
			// Without accounts nobody can sign in; protected operations
			// answer 401 and sign-in answers 503.
			log.Error("sign-in is not ready", "err", err)
		} else {
			o, err := newOIDC(cfg, s, accounts, log)
			if err != nil {
				log.Error("OpenID Connect settings can't be used", "err", err)
				return 2
			}
			if o != nil {
				accounts.OIDC = o
				a.Go(o.Run)
			}
			a.UseAccounts(accounts)
		}
	}
	if err := a.Run(ctx); err != nil {
		log.Error("dashboard stopped with an error", "err", err)
		return 1
	}
	return 0
}

// loadSecretKey loads the key that encrypts authenticator secrets and
// notification destination secrets, and registers the "secret_key"
// readiness check. With no key file configured the key is generated in
// the state directory, but only while no secret of either kind is stored:
// a new key would leave stored secrets unreadable. A key that
// can't be loaded leaves second factors failing closed, never skipped,
// and readiness says so. The log never holds the key or its path's
// contents.
func loadSecretKey(ctx context.Context, file, stateDir string, s store.Store, register func(string, httpapi.CheckFunc), log *slog.Logger) *identity.SecretKey {
	stored, err := s.SecondFactors().SecretsNotUnder(ctx, "")
	sealed, derr := s.Destinations().SecretsNotUnder(ctx, "")
	key, kerr := identity.LoadSecretKey(identity.SecretKeySource{
		File: file, StateDir: stateDir, MayGenerate: err == nil && derr == nil && stored == 0 && sealed == 0,
	})
	if kerr != nil {
		log.Error("secret key for authenticator codes is not loaded", "err", kerr, "configured_file", file != "")
		key = nil
	}
	register("secret_key", identity.SecretKeyReadiness(s.SecondFactors(), key, file != ""))
	return key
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

// openStore opens the configured store engine (SQLite in the v4 state
// directory, or PostgreSQL when DASHBOARD_STORE says so) and registers the
// "store" readiness check. When the state directory is not ready or the
// store cannot be opened, readiness fails with a message that holds no
// path or URL, and no other store is opened in its place. Only a setting
// that can't be used, such as an unreadable URL file, is returned as an
// error and stops the start.
func openStore(ctx context.Context, cfg config.StoreSettings, st *statedir.State, register func(string, httpapi.CheckFunc), log *slog.Logger) (store.Store, error) {
	if st == nil {
		register("store", func(context.Context) error { return errors.New("store: v4 state is not ready") })
		return nil, nil
	}
	s, attrs, err := storeopen.Open(ctx, cfg, st.Dir, st.Marker.InstallID)
	var ce *storeopen.ConfigError
	if errors.As(err, &ce) {
		return nil, err
	}
	if err != nil {
		log.Error("store is not ready", "err", err, "engine", cfg.Engine)
		msg := store.PublicMessage(err)
		register("store", func(context.Context) error { return errors.New(msg) })
		return nil, nil
	}
	register("store", func(ctx context.Context) error {
		if err := s.Ping(ctx); err != nil {
			return errors.New(store.PublicMessage(err))
		}
		return nil
	})
	log.Info("store opened", attrs...)
	return s, nil
}

// agentKnown reports whether an agent ID names the configured agent or a
// stored one, to check the agents an API token is limited to.
func agentKnown(cfg config.Config, s store.Store) func(context.Context, string) (bool, error) {
	return func(ctx context.Context, id string) (bool, error) {
		if a := cfg.Agent(); a.Configured() && a.ID == id {
			return true, nil
		}
		_, err := s.Agents().Get(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
}

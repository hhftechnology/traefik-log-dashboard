// Package app wires configuration, logging and the HTTP API into one
// process with a clean start and a bounded, graceful shutdown.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/web"
)

// App is the dashboard process. Build it with New, register readiness
// checks and background workers, then call Run.
type App struct {
	cfg       config.Config
	log       *slog.Logger
	readiness *httpapi.Readiness
	handler   http.Handler

	workCtx  context.Context
	stopWork context.CancelFunc
	workers  sync.WaitGroup

	agent       *agentclient.Client
	streamAgent *stream.Agent
	stream      *stream.Handler
	setup       *setupSlot
	ingest      *ingest.Manager
	accounts    *accountsSlot
	metrics     metricsSlot
	retention   retentionSlot
	agents      agentsSlot
	archive     archiveSlot
	alerts      alertsSlot
	health      *healthSlot
	geo         *geo.Resolver
	agentOps    agentOpsSlot
	audit       auditSlot
	releases    *releases.Checker
	settings    settingsSlot
}

// Option changes how New builds the process.
type Option func(*options)

type options struct {
	auth auth.Authenticator
}

// WithAuthenticator sets how callers are authenticated, for tests. Without
// it the session cookie of a signed-in user is accepted once UseAccounts
// has run, and every caller is refused before that.
func WithAuthenticator(a auth.Authenticator) Option {
	return func(o *options) { o.auth = a }
}

// New builds the process from loaded configuration. It reads the web
// app's index.html and opens nothing else: the agent client connects when
// ingestion starts or the first reader of the agent's stream arrives,
// whichever comes first, and later packets add the schedulers. A web build that
// cannot be served under the base path is an error; a missing one only
// leaves the API on its own. StartIngest adds the ingest pipelines once
// the store is open.
func New(cfg config.Config, log *slog.Logger, opts ...Option) (*App, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	// Every operation must name its permission before anything is served.
	if err := httpapi.CheckRoutes(); err != nil {
		return nil, err
	}
	webApp, err := newWeb(cfg)
	if err != nil {
		return nil, err
	}
	for _, w := range webApp.Warnings() {
		log.Warn(w, "web_dir", cfg.WebDir())
	}
	for _, w := range httpapi.HeldToContract(cfg.UI()) {
		log.Warn(w)
	}
	readiness := httpapi.NewReadiness()
	workCtx, stopWork := context.WithCancel(context.Background())
	a := &App{
		cfg:       cfg,
		log:       log,
		readiness: readiness,
		workCtx:   workCtx,
		stopWork:  stopWork,
		setup:     &setupSlot{},
		accounts:  &accountsSlot{},
		health:    &healthSlot{},
	}
	readiness.SetAgents(a.health.Summary)
	if o.auth == nil {
		o.auth = a.accounts
	}
	var agent *stream.Agent
	if s := cfg.Agent(); s.Configured() {
		client, err := agentclient.New(s.URL, s.Token, agentclient.Options{
			ConnectTimeout: s.ConnectTimeout,
			IdleTimeout:    s.StreamIdleTimeout,
		})
		if err != nil {
			stopWork()
			return nil, fmt.Errorf("agent %s: %w", s.ID, err)
		}
		a.agent = client
		agent = &stream.Agent{ID: s.ID, Client: client}
		a.streamAgent = agent
	}
	a.geo = newGeo(cfg.GeoIP(), log, readiness)
	a.Go(a.geo.Run)
	a.releases = a.newReleases()
	changes := policy.NewChanges()
	a.stream = stream.New(stream.Options{
		Auth:        o.auth,
		Policy:      a.accounts,
		Changes:     changes,
		Agent:       agent,
		Logger:      log,
		Done:        workCtx.Done(),
		MaxDuration: cfg.StreamMaxDuration(),
	})
	a.handler = httpapi.NewHandler(httpapi.Options{
		Logger:       log,
		MaxBodyBytes: cfg.MaxRequestBodyBytes(),
		Readiness:    readiness,
		UI:           cfg.UI(),
		Web:          webApp,
		Setup:        a.setup,
		Auth:         o.auth,
		Accounts:     a.accounts.get,
		Policy:       a.accounts,
		Changes:      changes,
		Stream:       a.stream,
		Metrics:      a.metrics.source,
		Retention:    a.retention.get,
		Agents:       a.agents.get,
		Archive:      a.archive.get,
		AgentHealth:  a.health,
		Alerts:       a.alerts.get,
		Geography:    a.geo,
		AgentOps:     &a.agentOps,
		// Forwarded headers count only from these peers.
		TrustedProxies: cfg.Proxy().Trusted,
		AuditLog:       a.audit.get,
		Releases:       a.releases,
		AgentVersions:  a.agentVersions,
		Settings:       a.settings.get,
	})
	return a, nil
}

// newGeo loads the local GeoIP database, if one is set and lookups are
// on. A missing or bad file never stops the start: it is reported by the
// GeoIP status and by an optional "geoip" readiness check, without its
// path. Its Run, started by New, picks up a replaced file. Remote
// providers are asked only when configured, and never at start.
func newGeo(s config.GeoIPSettings, log *slog.Logger, readiness *httpapi.Readiness) *geo.Resolver {
	if !s.Enabled {
		return geo.New(geo.Options{Logger: log})
	}
	o := geo.Options{Path: s.LocalDBPath, ReloadInterval: s.ReloadInterval, Logger: log,
		MaxRemoteLookups: s.MaxRemoteLookups, Workers: s.LookupConcurrency, Internal: s.InternalRanges,
		CacheTTL: s.CacheTTL, UnknownCacheTTL: s.UnknownCacheTTL, CacheMaxEntries: s.CacheMaxEntries}
	if ps := geoProviders(s.Providers, log); len(ps) > 0 {
		o.Remote = geo.NewChain(geo.ChainOptions{Providers: ps, Timeout: s.LookupTimeout,
			Concurrency: s.LookupConcurrency, Logger: log})
	}
	r := geo.New(o)
	if s.LocalDBPath != "" {
		readiness.Register("geoip", false, func(context.Context) error {
			st := r.Status()
			switch {
			case st.Error != "" && st.Loaded:
				return fmt.Errorf("%s; the last good copy is still in use", st.Error)
			case st.Error != "":
				return errors.New(st.Error)
			}
			return nil
		})
	}
	return r
}

// geoProviders builds the configured providers. A key file that cannot be
// read leaves its provider out, with a warning that names the file but
// never shows its contents; the start goes on.
func geoProviders(settings []config.GeoIPProvider, log *slog.Logger) []geo.Provider {
	client := geo.NewClient()
	var ps []geo.Provider
	for _, p := range settings {
		spec := geo.Spec{Kind: geo.Kind(p.Kind), BaseURL: p.BaseURL}
		if p.KeyFile != "" {
			key, err := readKeyFile(p.KeyFile)
			if err != nil {
				log.Warn("the GeoIP provider is off: its key file could not be read", "provider", p.Kind,
					"path", p.KeyFile, "reason", err.Error())
				continue
			}
			spec.Key = key
		}
		prov, err := geo.NewProvider(spec, client)
		if err != nil { // config.Load has already checked it
			log.Warn("the GeoIP provider is off", "provider", p.Kind, "reason", err.Error())
			continue
		}
		ps = append(ps, prov)
		log.Info("GeoIP provider on", "provider", prov.Name(), "keyed", spec.Key != "")
	}
	return ps
}

// readKeyFile reads an API key: one line of at most 1 KiB.
func readKeyFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errors.Unwrap(err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 1025))
	key := strings.TrimSpace(string(b))
	switch {
	case err != nil:
		return "", errors.New("read failed")
	case len(b) > 1024:
		return "", errors.New("the file is over 1 KiB")
	case key == "" || strings.ContainsAny(key, " \t\r\n"):
		return "", errors.New("want one key on one line")
	}
	return key, nil
}

// newWeb prepares the web app handler and its runtime-config.js.
func newWeb(cfg config.Config) (*web.Handler, error) {
	settings, err := httpapi.RuntimeConfig(cfg.UI())
	if err != nil {
		return nil, err
	}
	script, err := web.RuntimeConfigScript(settings)
	if err != nil {
		return nil, err
	}
	o := web.Options{BasePath: cfg.UI().BasePath, RuntimeConfig: script, MapSources: mapSources(cfg.UI().Map)}
	if dir := cfg.WebDir(); dir != "" {
		o.Files = os.DirFS(dir)
	}
	h, err := web.New(o)
	if err != nil {
		return nil, fmt.Errorf("web app in %s: %w", cfg.WebDir(), err)
	}
	return h, nil
}

// mapSources lists the outside hosts the geography map may load from, as
// Content-Security-Policy sources. The default styles keep everything on
// their own host. A style of the operator's own may name tiles, fonts and
// sprites on any host, so it allows its whole scheme.
func mapSources(m config.MapSettings) []string {
	if !m.Enabled {
		return nil
	}
	var out []string
	for _, style := range []string{m.LightStyleURL, m.DarkStyleURL} {
		u, err := url.Parse(style)
		if err != nil {
			continue // config checked it at start
		}
		source := u.Scheme + ":"
		if style == config.DefaultMapStyleLight || style == config.DefaultMapStyleDark {
			source += "//" + u.Host
		}
		if !slices.Contains(out, source) {
			out = append(out, source)
		}
	}
	return out
}

// StartIngest starts one ingest pipeline per registered agent, writing
// to st, and stops them when shutdown begins. Ingestion runs whether or
// not anyone has the dashboard open. Call it once, before Run.
func (a *App) StartIngest(st store.Ingest, sinks ...ingest.Sink) *ingest.Manager {
	m := ingest.NewManager(a.workCtx, ingest.ManagerOptions{Store: st, Sinks: sinks, Logger: a.log})
	a.ingest = m
	if a.streamAgent != nil {
		m.Start(a.streamAgent.ID, ingest.HubSource{Hubs: a.stream.Hubs(), Agent: a.streamAgent})
	}
	a.Go(func(ctx context.Context) {
		<-ctx.Done()
		m.Wait()
	})
	return m
}

// RemoveAgent stops the agent's ingest pipeline and closes its hub, so its
// open streams end.
func (a *App) RemoveAgent(id string) {
	if a.ingest != nil {
		a.ingest.Stop(id)
	}
	a.stream.Hubs().RemoveAgent(id)
	a.agentOps.forget(id)
}

// RegisterReadiness adds a required check to GET /api/v1/health/ready.
func (a *App) RegisterReadiness(name string, check httpapi.CheckFunc) {
	a.readiness.Register(name, true, check)
}

// Go runs a background worker. Its context ends when shutdown begins, and
// shutdown waits for it to return.
func (a *App) Go(worker func(ctx context.Context)) {
	a.workers.Go(func() { worker(a.workCtx) })
}

// Run listens on the configured address and serves until ctx ends.
func (a *App) Run(ctx context.Context) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", a.cfg.ListenAddr())
	if err != nil {
		return fmt.Errorf("listen on %s: %w", a.cfg.ListenAddr(), err)
	}
	return a.Serve(ctx, ln)
}

// Serve serves on ln until ctx ends, then stops taking connections, lets
// in-flight requests finish within the shutdown timeout and waits for
// background workers. Past the timeout it closes what is left and returns
// an error wrapping context.DeadlineExceeded.
func (a *App) Serve(ctx context.Context, ln net.Listener) error {
	srv := httpapi.NewServer("", a.handler, a.log)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	a.log.Info("listening", "addr", ln.Addr().String())

	select {
	case err := <-served:
		a.stopWork()
		a.workers.Wait()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	a.log.Info("shutting down", "timeout", a.cfg.ShutdownTimeout().String())
	a.stopWork()
	sctx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout())
	defer cancel()
	err := srv.Shutdown(sctx)
	if err != nil {
		_ = srv.Close()
		err = fmt.Errorf("shutdown did not finish in %s: %w", a.cfg.ShutdownTimeout(), err)
	}
	if serr := <-served; err == nil && serr != nil && !errors.Is(serr, http.ErrServerClosed) {
		err = fmt.Errorf("serve: %w", serr)
	}
	a.workers.Wait()
	// The hubs stopped when shutdown began; their agent requests are closed
	// once they return.
	a.stream.Hubs().Wait()
	if a.agent != nil {
		a.agent.CloseIdleConnections()
	}
	if err != nil {
		a.log.Error("shutdown cut short", "err", err)
		return err
	}
	a.log.Info("stopped")
	return nil
}

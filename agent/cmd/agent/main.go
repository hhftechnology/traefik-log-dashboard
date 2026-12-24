package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/middleware"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/routes"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logger"
)

// registerRoutes sets the scope each route needs. A credential with only
// read can't open a stream or reach the host's system data.
//
// The v1 routes are the ones the dashboard calls (T11.5); each is a typed
// operation, not a passthrough. The v3 routes stay for v3 dashboards until
// the Express server is retired (T24.4). v3's /stream and /resources aliases
// had no caller and are gone (B3, provisional).
func registerRoutes(mux *http.ServeMux, chain middleware.Middleware, handler *routes.Handler, authenticator *auth.Authenticator) {
	read := func(h http.HandlerFunc) http.HandlerFunc { return authenticator.Require(auth.ScopeRead, h) }
	stream := func(h http.HandlerFunc) http.HandlerFunc { return authenticator.Require(auth.ScopeStream, h) }
	system := func(h http.HandlerFunc) http.HandlerFunc { return authenticator.Require(auth.ScopeSystem, h) }

	// v3 status: anyone gets {"status":"ok"}; a credential with the system
	// scope also gets the paths and counters.
	mux.HandleFunc("/api/logs/status", middleware.Apply(chain, authenticator.Optional(handler.HandleStatus)))

	// Log reads.
	mux.HandleFunc("/api/logs/access", middleware.Apply(chain, read(handler.HandleAccessLogs)))
	mux.HandleFunc("/api/logs/error", middleware.Apply(chain, read(handler.HandleErrorLogs)))
	mux.HandleFunc("/api/logs/get", middleware.Apply(chain, read(handler.HandleGetLog)))

	// Log streams.
	mux.HandleFunc("/api/logs/stream", middleware.Apply(chain, stream(handler.HandleStreamAccessLogs)))
	// v1 log stream with a historical tail and typed events (T06.3, T10.5).
	// Only the dashboard calls it.
	mux.HandleFunc("/api/v1/logs/stream", middleware.Apply(chain, stream(handler.HandleStreamLogs)))

	// System endpoints.
	mux.HandleFunc("/api/system/logs", middleware.Apply(chain, system(handler.HandleSystemLogs)))
	mux.HandleFunc("/api/system/resources", middleware.Apply(chain, system(handler.HandleSystemResources)))
	// Notification proxy: browsers can't POST to Discord/Telegram directly.
	// Retired with server-side delivery (T13.3).
	mux.HandleFunc("/api/notify", middleware.Apply(chain, system(handler.HandleNotify)))

	// v1 operations the dashboard forwards to (T11.5).
	mux.HandleFunc("GET /api/v1/status", middleware.Apply(chain, authenticator.RequireAny(handler.HandleV1Status)))
	mux.HandleFunc("GET /api/v1/system", middleware.Apply(chain, system(handler.HandleV1System)))
	mux.HandleFunc("GET /api/v1/logs/access", middleware.Apply(chain, read(handler.HandleV1AccessLogs)))
	mux.HandleFunc("GET /api/v1/logs/error", middleware.Apply(chain, read(handler.HandleV1ErrorLogs)))
	mux.HandleFunc("GET /api/v1/log-files", middleware.Apply(chain, system(handler.HandleV1LogFiles)))
	mux.HandleFunc("GET /api/v1/log-files/{fileName}", middleware.Apply(chain, read(handler.HandleV1LogFile)))
}

// healthLivePath is the agent's liveness route: no token, outside the rate
// limiter, so container probes and the dashboard's health checker never get
// 429 (#216, #165).
const healthLivePath = "/api/v1/health/live"

// registerHealth adds the liveness route with recovery and security headers
// only. Its body says the process serves and nothing else: no paths,
// settings or version (the authenticated status belongs to T11.5).
func registerHealth(mux *http.ServeMux) {
	chain := middleware.Chain(middleware.Recovery(), middleware.SecurityHeaders())
	live := middleware.Apply(chain, func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	})
	// GET also answers HEAD. The pattern is a literal so the route checks
	// read it; healthLivePath names the same path.
	mux.HandleFunc("GET /api/v1/health/live", live)
}

// newAuthenticator builds the agent's credential set and says how many
// credentials are in force, never which.
func newAuthenticator(cfg *config.Config) (*auth.Authenticator, error) {
	a, err := auth.New(auth.Options{Token: cfg.AuthToken, TokensFile: cfg.AuthTokensFile, Disabled: cfg.AuthDisabled})
	if err != nil {
		return nil, err
	}
	if a.Disabled() {
		logger.Log.Printf("Warning: authentication is turned off (TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true): anyone who can reach this agent can read its logs")
	} else {
		logger.Log.Printf("Authentication: enabled, %d credential(s)", a.Count())
	}
	a.OnReload(func(n int, err error) {
		if err != nil {
			logger.Log.Printf("Warning: agent credentials not reloaded, the previous ones stay in force: %v", err)
			return
		}
		logger.Log.Printf("Agent credentials reloaded: %d credential(s)", n)
	})
	return a, nil
}

// credentialReloadInterval is how often the credential file is checked
// for changes.
const credentialReloadInterval = 2 * time.Second

// openState prepares the agent's v4 state directory and logs the result.
// The v3 agent has no readiness endpoint, so a failure stops the start.
func openState(ctx context.Context, cfg *config.Config) (*statedir.State, error) {
	o := statedir.ForConfig(cfg)
	st, err := statedir.Open(ctx, o)
	if err != nil {
		return nil, err
	}
	logger.Log.Printf("State directory: %s (install %s)", st.Dir, st.Marker.InstallID)
	switch {
	case st.Created && st.LegacyDetected():
		logger.Log.Printf("Warning: %s v3 files: %v", statedir.NoticeText, st.LegacyFound)
	case st.Created:
		logger.Log.Printf("v4 state created")
	default:
		logger.Log.Printf("v4 state reused (v3 position file present: %v)", st.LegacyDetected())
	}
	return st, nil
}

func main() {
	// healthcheck, version and help run instead of the agent.
	if len(os.Args) > 1 {
		os.Exit(subcommand(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
	}

	// Load configuration
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		logger.Log.Fatalf("Invalid configuration: %v", err)
	}

	// Two slots: the first signal starts a graceful stop, a second one
	// forces the exit.
	quit := make(chan os.Signal, 2)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	os.Exit(run(cfg, quit, nil))
}

// run starts the agent and serves until a signal arrives on quit, then stops
// gracefully and returns the exit code. ready, when set, is called once the
// listener is open.
func run(cfg *config.Config, quit <-chan os.Signal, ready func(*state.StateManager, net.Addr)) int {
	logger.Log.Printf("Starting Traefik Log Dashboard Agent %s (commit %s, built %s)", buildinfo.Version, buildinfo.Commit, buildinfo.BuildTime)
	logger.Log.Printf("Access Log Path: %s", cfg.AccessPath)
	logger.Log.Printf("Error Log Path: %s", cfg.ErrorPath)
	logger.Log.Printf("System Monitoring: %v", cfg.SystemMonitoring)
	logger.Log.Printf("Listen address: %s", cfg.ListenAddr)
	for _, w := range cfg.Warnings {
		logger.Log.Printf("Warning: %s", w)
	}

	// Without a credential the agent does not start, unless
	// authentication is turned off on purpose.
	authenticator, err := newAuthenticator(cfg)
	if err != nil {
		logger.Log.Printf("Cannot start: %v", err)
		return 1
	}

	// Prepare the v4 state directory before any state is read. v3's
	// position file is only checked for, never read or written.
	st, err := openState(context.Background(), cfg)
	if err != nil {
		logger.Log.Printf("Cannot start: %v", err)
		return 1
	}

	// Open the checkpoints in the v4 state directory. A corrupt file is
	// left as it is; durable readers then stay stopped and the status
	// payload says why.
	stateManager, err := state.Open(cfg)
	if err != nil {
		logger.Log.Printf("Cannot start: %v", err)
		return 1
	}
	if s := stateManager.CheckpointStatus(); s != nil && s.State == state.CheckpointStateCorrupt {
		logger.Log.Printf("Warning: %s: %v", stateManager.Checkpoints().Path(), state.ErrCheckpointCorrupt)
	}

	// Initialize route handler
	handler := routes.NewHandler(cfg, stateManager)
	handler.SetMigration(routes.Migration{LegacyDetected: st.LegacyDetected(), Notice: statedir.NoticeText})

	// Stream cursors are bound to this install with a key kept in the v4
	// state directory.
	cursorKey, err := routes.LoadCursorKey(st.Dir)
	if err != nil {
		logger.Log.Printf("Cannot start: stream cursor key: %v", err)
		_ = stateManager.Close(context.Background())
		return 1
	}
	handler.SetStreamIdentity(st.Marker.InstallID, cursorKey)

	// Handlers get a base context that is cancelled when the agent stops,
	// so open streams end instead of holding the shutdown.
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	handler.SetBaseContext(baseCtx)

	// The credential file is read again when it changes and on SIGHUP.
	go authenticator.Watch(baseCtx, credentialReloadInterval)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go func() {
		for {
			select {
			case <-baseCtx.Done():
				return
			case <-hup:
				_ = authenticator.Reload()
			}
		}
	}()
	server := &http.Server{
		Addr:        cfg.ListenAddr,
		Handler:     buildMux(cfg, handler, authenticator),
		BaseContext: func(net.Listener) context.Context { return baseCtx },
	}

	ln, err := net.Listen("tcp", server.Addr)
	if err != nil {
		logger.Log.Printf("Server error: %v", err)
		_ = stateManager.Close(context.Background())
		return 1
	}
	serveErr := make(chan error, 1)
	go func() {
		logger.Log.Printf("Server listening on %s", ln.Addr())
		serveErr <- server.Serve(ln)
	}()
	if ready != nil {
		ready(stateManager, ln.Addr())
	}

	select {
	case <-quit:
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Log.Printf("Server error: %v", err)
			_ = stateManager.Close(context.Background())
			return 1
		}
	}
	return shutdown(server, cancelBase, stateManager, cfg.ShutdownTimeout, quit)
}

// shutdown stops accepting requests, ends open ones, then flushes the
// checkpoints, all within timeout. A second signal exits at once.
func shutdown(server *http.Server, cancelBase context.CancelFunc, sm *state.StateManager, timeout time.Duration, quit <-chan os.Signal) int {
	logger.Log.Printf("Shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	done := make(chan int, 1)
	go func() {
		code := 0
		shutErr := make(chan error, 1)
		go func() { shutErr <- server.Shutdown(ctx) }()
		cancelBase()
		if err := <-shutErr; err != nil {
			logger.Log.Printf("Server did not stop in time: %v", err)
			_ = server.Close()
			code = 1
		}
		if err := sm.Close(ctx); err != nil {
			logger.Log.Printf("Checkpoints were not flushed: %v", err)
			code = 1
		}
		done <- code
	}()

	select {
	case code := <-done:
		logger.Log.Printf("Server exited")
		return code
	case <-quit:
		logger.Log.Printf("Second signal: exiting without waiting for the checkpoint flush")
		return 1
	}
}

// buildMux registers the API routes and the dashboard or health fallback.
func buildMux(cfg *config.Config, handler *routes.Handler, authenticator *auth.Authenticator) *http.ServeMux {
	// Create middleware chain
	chain := middleware.Chain(
		middleware.Recovery(),
		middleware.SecurityHeaders(),
		middleware.RateLimit(cfg.RateLimitRPM, cfg.TrustedProxies...),
		middleware.MaliciousPatternScanner(),
		middleware.Logger(),
		middleware.CORS(middleware.DefaultCORSConfig()),
	)

	// Set up HTTP routes with middleware
	mux := http.NewServeMux()

	registerHealth(mux)
	registerRoutes(mux, chain, handler, authenticator)

	// SPA static file serving or JSON health check fallback
	distPath := filepath.Join("web", "dist")
	if info, err := os.Stat(distPath); err == nil && info.IsDir() {
		logger.Log.Printf("Serving dashboard from %s", distPath)
		fileServer := http.FileServer(http.Dir(distPath))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			// Let registered /api/ routes handle API requests
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.NotFound(w, r)
				return
			}

			// Serve static assets with long-lived cache
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				fileServer.ServeHTTP(w, r)
				return
			}

			// Check if the requested file exists on disk
			filePath := filepath.Join(distPath, filepath.Clean(r.URL.Path))
			if fi, err := os.Stat(filePath); err == nil && !fi.IsDir() {
				fileServer.ServeHTTP(w, r)
				return
			}

			// SPA fallback: serve index.html for all other routes
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			http.ServeFile(w, r, filepath.Join(distPath, "index.html"))
		})
	} else {
		// No dashboard build found — serve JSON health check
		mux.HandleFunc("/", middleware.Apply(chain, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"status":"ok","service":"traefik-log-dashboard-agent","version":%q}`, buildinfo.Version)
		}))
	}

	return mux
}

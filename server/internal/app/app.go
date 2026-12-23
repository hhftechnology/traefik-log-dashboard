// Package app wires configuration, logging and the HTTP API into one
// process with a clean start and a bounded, graceful shutdown.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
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
}

// New builds the process from loaded configuration. It opens nothing;
// later packets add the store, agent clients and schedulers.
func New(cfg config.Config, log *slog.Logger) *App {
	readiness := httpapi.NewReadiness()
	workCtx, stopWork := context.WithCancel(context.Background())
	return &App{
		cfg:       cfg,
		log:       log,
		readiness: readiness,
		handler: httpapi.NewHandler(httpapi.Options{
			Logger:       log,
			MaxBodyBytes: cfg.MaxRequestBodyBytes(),
			Readiness:    readiness,
		}),
		workCtx:  workCtx,
		stopWork: stopWork,
	}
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
	if err != nil {
		a.log.Error("shutdown cut short", "err", err)
		return err
	}
	a.log.Info("stopped")
	return nil
}

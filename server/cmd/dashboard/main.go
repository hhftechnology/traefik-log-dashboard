// Command dashboard runs the Traefik Log Dashboard API server.
//
// It reads its settings from the environment (see server/README.md),
// serves until it gets SIGINT or SIGTERM, then drains in-flight requests
// within DASHBOARD_SHUTDOWN_TIMEOUT.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/app"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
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
	if err := app.New(cfg, log).Run(ctx); err != nil {
		log.Error("dashboard stopped with an error", "err", err)
		return 1
	}
	return 0
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
)

// healthTimeout bounds the whole health probe, connection included.
const healthTimeout = 2 * time.Second

// livePath is the liveness route the healthcheck subcommand calls. The API
// answers under /api whatever DASHBOARD_BASE_PATH is.
const livePath = "/api/v1/health/live"

// subcommand runs "dashboard healthcheck" or "dashboard version" and returns
// the exit status. main calls it after runCommand (backup.go) has taken
// backup, restore, admin and help; any other argument is a usage error.
// With no arguments the server runs instead. healthcheck and version also
// take -h or --help.
func subcommand(args []string, stdout, stderr io.Writer) int {
	// healthcheck and version also take -h or --help, so an image can be
	// checked for the subcommand without starting anything.
	if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") &&
		(args[0] == "healthcheck" || args[0] == "version") {
		_, _ = fmt.Fprintln(stdout, "usage: dashboard [healthcheck | version [--json] | backup | restore | admin | help]")
		return 0
	}
	// The build's version, source revision and API version (internal/
	// buildinfo, set by the image build); --json prints them as JSON.
	if len(args) == 2 && args[0] == "version" && args[1] == "--json" {
		_ = json.NewEncoder(stdout).Encode(buildinfo.Get())
		return 0
	}
	if len(args) == 1 {
		switch args[0] {
		case "healthcheck":
			return healthcheck(os.LookupEnv, stderr)
		case "version":
			_, _ = fmt.Fprintln(stdout, "dashboard", buildinfo.Get())
			return 0
		}
	}
	_, _ = fmt.Fprintln(stderr, "usage: dashboard [healthcheck | version [--json] | backup | restore | admin | help]")
	return 2
}

// healthcheck asks the server running on this host for its liveness, using
// the same settings as the server, and returns 0 when it answers 200. It
// lets a container probe its own health with no shell, curl or wget in the
// image.
func healthcheck(env func(string) (string, bool), stderr io.Writer) int {
	cfg, err := config.Load(env)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	url, err := probeURL(cfg.ListenAddr())
	if err == nil {
		err = probe(url)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	return 0
}

// probeURL turns the listen address into the URL of the live route. A
// wildcard or empty host is reached on loopback.
func probeURL(listenAddr string) (string, error) {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "", fmt.Errorf("listen address %q: %w", listenAddr, err)
	}
	if host == "" {
		host = "127.0.0.1"
	} else if addr, err := netip.ParseAddr(host); err == nil && addr.IsUnspecified() {
		host = "127.0.0.1"
		if addr.Is6() {
			host = "::1"
		}
	}
	return "http://" + net.JoinHostPort(host, port) + livePath, nil
}

// probe sends one GET and wants a 200. It never goes through a proxy.
func probe(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", url, resp.StatusCode)
	}
	return nil
}

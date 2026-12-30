package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

// healthTimeout bounds the whole health probe, connection included.
const healthTimeout = 2 * time.Second

const subcommandUsage = `usage: agent [healthcheck | version | help]

  (no argument)  start the agent
  healthcheck    exit 0 when the agent on this host answers on its listen
                 address (TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR, :5000 by default), else 1
  version        print the version, the source revision and the API version;
                 version --json prints them as JSON
  help           print this text`

// subcommand runs "agent healthcheck", "agent version" or "agent help" and
// returns the exit status. main calls it only when arguments are given;
// with none the agent starts. healthcheck and version also take -h or
// --help.
func subcommand(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") &&
		(args[0] == "healthcheck" || args[0] == "version") {
		_, _ = fmt.Fprintln(stdout, subcommandUsage)
		return 0
	}
	if len(args) == 2 && args[0] == "version" && args[1] == "--json" {
		_ = json.NewEncoder(stdout).Encode(buildinfo.Get())
		return 0
	}
	if len(args) == 1 {
		switch args[0] {
		case "healthcheck":
			return healthcheck(getenv, stderr)
		case "version":
			_, _ = fmt.Fprintln(stdout, "agent", buildinfo.Get())
			return 0
		case "help", "-h", "--help":
			_, _ = fmt.Fprintln(stdout, subcommandUsage)
			return 0
		}
	}
	_, _ = fmt.Fprintln(stderr, subcommandUsage)
	return 2
}

// healthcheck asks the agent running on this host for its liveness on the
// address the agent listens on, read as the agent reads it, and returns 0
// when it answers 200. It lets a container probe its own health with no
// shell, curl or wget in the image, and it never depends on the log files,
// a token or a dashboard.
func healthcheck(getenv func(string) string, stderr io.Writer) int {
	addr, _ := config.ListenAddrFrom(getenv)
	url, err := probeURL(addr)
	if err == nil {
		err = probe(url)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	return 0
}

// probeURL turns a listen address into the URL of the liveness route. A
// wildcard or empty host is reached on loopback.
func probeURL(listenAddr string) (string, error) {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "", fmt.Errorf("listen address %q: %w", listenAddr, err)
	}
	if host == "" {
		host = "127.0.0.1"
	} else if a, err := netip.ParseAddr(host); err == nil && a.IsUnspecified() {
		host = "127.0.0.1"
		if a.Is6() {
			host = "::1"
		}
	}
	return "http://" + net.JoinHostPort(host, port) + healthLivePath, nil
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

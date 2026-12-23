package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo"
)

// healthTimeout bounds the whole health probe, connection included.
const healthTimeout = 2 * time.Second

// statusPath is the route the healthcheck subcommand calls. It needs no
// token and answers as soon as the server listens, whatever the log files
// hold.
const statusPath = "/api/logs/status"

const subcommandUsage = `usage: agent [healthcheck | version | help]

  (no argument)  start the agent
  healthcheck    exit 0 when the agent on this host answers on PORT, else 1
  version        print the version and the commit the binary was built from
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
	if len(args) == 1 {
		switch args[0] {
		case "healthcheck":
			return healthcheck(getenv, stderr)
		case "version":
			_, _ = fmt.Fprintf(stdout, "agent %s (%s, built %s)\n", buildinfo.Version, buildinfo.Commit, buildinfo.BuildTime)
			return 0
		case "help", "-h", "--help":
			_, _ = fmt.Fprintln(stdout, subcommandUsage)
			return 0
		}
	}
	_, _ = fmt.Fprintln(stderr, subcommandUsage)
	return 2
}

// healthcheck asks the agent running on this host for its status on the
// port the agent listens on (PORT, 5000 by default) and returns 0 when it
// answers 200. It lets a container probe its own health with no shell,
// curl or wget in the image, and it never depends on the log files or on a
// dashboard.
func healthcheck(getenv func(string) string, stderr io.Writer) int {
	port := getenv("PORT")
	if port == "" {
		port = "5000"
	}
	url := "http://" + net.JoinHostPort("127.0.0.1", port) + statusPath
	if err := probe(url); err != nil {
		_, _ = fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	return 0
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

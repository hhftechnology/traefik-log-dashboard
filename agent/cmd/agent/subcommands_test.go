package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// portOf returns an environment whose PORT is the port of addr.
func portOf(t *testing.T, addr string) func(string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return func(k string) string {
		if k == "PORT" {
			return port
		}
		return ""
	}
}

func TestHealthcheck(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   int
	}{
		{http.StatusOK, 0},
		{http.StatusServiceUnavailable, 1},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != healthLivePath {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(tc.status)
		}))
		var stderr bytes.Buffer
		got := healthcheck(portOf(t, srv.Listener.Addr().String()), &stderr)
		srv.Close()
		if got != tc.want {
			t.Errorf("status %d: healthcheck = %d, want %d (%s)", tc.status, got, tc.want, stderr.String())
		}
	}
}

// TestHealthcheckListenAddr: the probe follows the agent's own listen
// setting, and a wildcard host is probed on loopback.
func TestHealthcheckListenAddr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != healthLivePath || r.Header.Get("Authorization") != "" {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	env := func(k string) string {
		switch k {
		case "TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR":
			return "0.0.0.0:" + port
		case "PORT":
			return "1" // ignored while the agent's own setting is set
		}
		return ""
	}
	var stderr bytes.Buffer
	if got := healthcheck(env, &stderr); got != 0 {
		t.Fatalf("healthcheck = %d, want 0 (%s)", got, stderr.String())
	}
}

func TestHealthcheckNothingListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	var stderr bytes.Buffer
	if got := healthcheck(portOf(t, addr), &stderr); got != 1 {
		t.Fatalf("healthcheck = %d, want 1", got)
	}
	if !strings.HasPrefix(stderr.String(), "unhealthy:") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestHealthcheckTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	start := time.Now()
	if got := healthcheck(portOf(t, srv.Listener.Addr().String()), &bytes.Buffer{}); got != 1 {
		t.Fatalf("healthcheck = %d, want 1", got)
	}
	if d := time.Since(start); d > healthTimeout+time.Second {
		t.Errorf("healthcheck took %s, want about %s", d, healthTimeout)
	}
}

func TestSubcommandUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"version"}, 0},
		{[]string{"version", "--json"}, 0},
		{[]string{"version", "--yaml"}, 2},
		{[]string{"help"}, 0},
		{[]string{"--help"}, 0},
		{[]string{"healthcheck", "--help"}, 0},
		{[]string{"version", "-h"}, 0},
		{[]string{"serve"}, 2},
		{[]string{"healthcheck", "extra"}, 2},
	} {
		var stdout, stderr bytes.Buffer
		if got := subcommand(tc.args, func(string) string { return "" }, &stdout, &stderr); got != tc.want {
			t.Errorf("subcommand(%q) = %d, want %d", tc.args, got, tc.want)
		}
	}
	var stdout bytes.Buffer
	subcommand([]string{"version"}, func(string) string { return "" }, &stdout, &bytes.Buffer{})
	if !strings.HasPrefix(stdout.String(), "agent dev (") {
		t.Errorf("version printed %q", stdout.String())
	}
}

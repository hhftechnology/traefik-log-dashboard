package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbeURL(t *testing.T) {
	cases := map[string]string{
		":3000":          "http://127.0.0.1:3000" + livePath,
		"0.0.0.0:3000":   "http://127.0.0.1:3000" + livePath,
		"[::]:8080":      "http://[::1]:8080" + livePath,
		"10.1.2.3:3000":  "http://10.1.2.3:3000" + livePath,
		"localhost:3000": "http://localhost:3000" + livePath,
	}
	for addr, want := range cases {
		got, err := probeURL(addr)
		if err != nil || got != want {
			t.Errorf("probeURL(%q) = %q, %v; want %q", addr, got, err, want)
		}
	}
	if _, err := probeURL("3000"); err == nil {
		t.Error(`probeURL("3000") gave no error`)
	}
}

// listenOn returns an environment that points the healthcheck at addr.
func listenOn(addr string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		if k == "DASHBOARD_LISTEN_ADDR" {
			return addr, true
		}
		return "", false
	}
}

// serve starts a test server on loopback that answers the live route with
// status and returns an environment pointing the healthcheck at it.
func serve(t *testing.T, status int) func(string) (string, bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != livePath {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return listenOn(":" + port)
}

func TestHealthcheck(t *testing.T) {
	var stderr bytes.Buffer
	if code := healthcheck(serve(t, http.StatusOK), &stderr); code != 0 {
		t.Fatalf("healthy server: exit %d, stderr %q", code, stderr.String())
	}

	stderr.Reset()
	if code := healthcheck(serve(t, http.StatusServiceUnavailable), &stderr); code != 1 {
		t.Fatalf("503: exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "503") {
		t.Errorf("stderr %q does not name the status", stderr.String())
	}

	// Nothing listening: a port on loopback that was just closed.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	stderr.Reset()
	if code := healthcheck(listenOn(addr), &stderr); code != 1 {
		t.Fatalf("no server: exit %d, want 1", code)
	}

	// A setting the server would refuse makes the probe unhealthy too.
	stderr.Reset()
	bad := func(k string) (string, bool) {
		if k == "DASHBOARD_LOG_LEVEL" {
			return "loud", true
		}
		return "", false
	}
	if code := healthcheck(bad, &stderr); code != 1 {
		t.Fatalf("bad setting: exit %d, want 1", code)
	}
}

func TestSubcommandUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := subcommand([]string{"version"}, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "dashboard dev (revision unknown, API ") {
		t.Errorf("version: exit %d, out %q", code, out.String())
	}
	for _, args := range [][]string{{"serve"}, {"healthcheck", "extra"}, {"version", "-v"}} {
		errOut.Reset()
		if code := subcommand(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage:") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut.String())
		}
	}
	for _, args := range [][]string{{"healthcheck", "--help"}, {"version", "-h"}} {
		out.Reset()
		if code := subcommand(args, &out, &errOut); code != 0 || !strings.Contains(out.String(), "usage:") {
			t.Errorf("%v: exit %d, stdout %q", args, code, out.String())
		}
	}
}

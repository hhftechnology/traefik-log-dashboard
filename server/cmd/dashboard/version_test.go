package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
)

// TestDashboardVersionEndpoint (#227): a dashboard built with a version and
// revision reports them from its version subcommand, and GET /api/v1/version
// answers, with no credential and before setup, with the build's version
// and the contract's API version and nothing else.
func TestDashboardVersionEndpoint(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	const (
		pkg      = "github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo"
		version  = "v9.9.9-test"
		revision = "0123456789abcdef0123456789abcdef01234567"
	)
	dockerfile, err := os.ReadFile(filepath.Join("..", "..", "..", "dashboard", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"version=${VERSION}", "revision=${REVISION}"} {
		if !strings.Contains(string(dockerfile), "-X "+pkg+"."+v) {
			t.Errorf("the dashboard Dockerfile does not set %s.%s", pkg, v)
		}
	}
	bin := filepath.Join(t.TempDir(), "dashboard")
	build := exec.Command("go", "build", "-o", bin, "-ldflags", "-X "+pkg+".version="+version+" -X "+pkg+".revision="+revision, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatalf("dashboard version: %v", err)
	}
	if want := "dashboard " + version + " (revision " + revision + ", API " + httpapi.APIVersion + ", "; !strings.HasPrefix(string(out), want) {
		t.Errorf("dashboard version printed %q, want it to start with %q", out, want)
	}
	out, err = exec.Command(bin, "version", "--json").Output()
	if err != nil {
		t.Fatalf("dashboard version --json: %v", err)
	}
	var info map[string]string
	if err := json.Unmarshal(out, &info); err != nil || info["version"] != version || info["revision"] != revision ||
		info["apiVersion"] != httpapi.APIVersion || !strings.HasPrefix(info["goVersion"], "go") || len(info) != 4 {
		t.Errorf("dashboard version --json = %s (%v)", out, err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	data := t.TempDir()
	cmd := exec.Command(bin)
	cmd.Dir = data
	cmd.Env = []string{
		"DASHBOARD_LISTEN_ADDR=" + addr,
		"DASHBOARD_DATA_DIR=" + data,
		"HOME=" + data,
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	var resp *http.Response
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if resp, err = http.Get("http://" + addr + "/api/v1/version"); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("the dashboard did not answer: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("GET /api/v1/version: %v", err)
	}
	if resp.StatusCode != http.StatusOK || got["version"] != version || got["apiVersion"] != httpapi.APIVersion || len(got) != 2 {
		t.Errorf("GET /api/v1/version = %d %v, want 200 with version %s and apiVersion %s only", resp.StatusCode, got, version, httpapi.APIVersion)
	}
}

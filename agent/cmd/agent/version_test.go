package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic build values the reproduce tests embed with -ldflags.
const (
	testVersion  = "v9.9.9-test"
	testRevision = "0123456789abcdef0123456789abcdef01234567"
	buildinfoPkg = "github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo"
)

// buildAgent builds the agent with the synthetic version and revision at
// the buildinfo path the Dockerfile uses, and returns the binary's path.
func buildAgent(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dockerfile, err := os.ReadFile(filepath.Join("..", "..", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"version=${VERSION}", "revision=${REVISION}"} {
		if !strings.Contains(string(dockerfile), "-X "+buildinfoPkg+"."+v) {
			t.Errorf("the Dockerfile does not set %s.%s", buildinfoPkg, v)
		}
	}
	bin := filepath.Join(t.TempDir(), "agent")
	build := exec.Command("go", "build", "-o", bin, "-ldflags",
		"-X "+buildinfoPkg+".version="+testVersion+" -X "+buildinfoPkg+".revision="+testRevision, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// TestAgentVersionNotHardcoded (#227): a built agent reports the version and
// revision the build embedded, at the root, in the v1 status and from its
// version subcommand, and never a fixed number such as 2.0.0.
func TestAgentVersionNotHardcoded(t *testing.T) {
	bin := buildAgent(t)

	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatalf("agent version: %v", err)
	}
	if want := fmt.Sprintf("agent %s (revision %s, API %s, ", testVersion, testRevision, "1.0.0"); !strings.HasPrefix(string(out), want) {
		t.Errorf("agent version printed %q, want it to start with %q", out, want)
	}
	out, err = exec.Command(bin, "version", "--json").Output()
	if err != nil {
		t.Fatalf("agent version --json: %v", err)
	}
	checkInfo(t, "version --json", out)

	root := t.TempDir()
	access := filepath.Join(root, "access.log")
	if err := os.WriteFile(access, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	const token = "synthetic-version-token"
	cmd := exec.Command(bin)
	cmd.Dir = root
	cmd.Env = []string{
		"TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR=" + addr,
		"TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN=" + token,
		"TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=" + access,
		"TRAEFIK_LOG_DASHBOARD_ERROR_PATH=" + filepath.Join(root, "error.log"),
		"TRAEFIK_LOG_DASHBOARD_STATE_DIR=" + filepath.Join(root, "data", "v4", "agent"),
		"POSITION_FILE=" + filepath.Join(root, "data", ".position"),
		"TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING=false",
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	get := func(path string, auth bool) []byte {
		t.Helper()
		var lastErr error
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			req, _ := http.NewRequest(http.MethodGet, "http://"+addr+path, nil)
			if auth {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			var body json.RawMessage
			err = json.NewDecoder(resp.Body).Decode(&body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || err != nil {
				t.Fatalf("GET %s = %d (%v)", path, resp.StatusCode, err)
			}
			return body
		}
		t.Fatalf("GET %s: the agent did not answer: %v", path, lastErr)
		return nil
	}

	var rootBody struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(get("/", false), &rootBody); err != nil || rootBody.Version != testVersion {
		t.Errorf("root reports version %q (%v), want %q", rootBody.Version, err, testVersion)
	}
	checkInfo(t, "GET /api/v1/status", get("/api/v1/status", true))
}

// checkInfo wants the JSON object to carry the synthetic version and
// revision and the agent API version as separate fields.
func checkInfo(t *testing.T, what string, body []byte) {
	t.Helper()
	var got struct {
		Version    string `json:"version"`
		Revision   string `json:"revision"`
		APIVersion string `json:"apiVersion"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("%s: %v: %s", what, err, body)
	}
	if got.Version != testVersion || got.Revision != testRevision || got.APIVersion != "1.0.0" {
		t.Errorf("%s = %+v, want version %s, revision %s, apiVersion 1.0.0", what, got, testVersion, testRevision)
	}
	if strings.Contains(string(body), "2.0.0") {
		t.Errorf("%s still reports 2.0.0: %s", what, body)
	}
}

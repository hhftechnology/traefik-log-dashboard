package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func goTool(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go command is not on PATH: %v", err)
	}
	return p
}

// TestReleaseBuildHasNoTestAuth builds the command the way a release does,
// with no build tags, and checks that the test identity package is neither
// a dependency nor a symbol of the binary.
func TestReleaseBuildHasNoTestAuth(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	const pkg = "github.com/hhftechnology/traefik-log-dashboard/server/internal/testauth"
	goBin := goTool(t)

	list := exec.Command(goBin, "list", "-deps", ".")
	list.Env = append(os.Environ(), "GOFLAGS=")
	deps, err := list.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, deps)
	}
	if strings.Contains(string(deps), pkg) {
		t.Fatalf("the release build depends on %s", pkg)
	}
	if !strings.Contains(string(deps), "/server/internal/stream") {
		t.Fatalf("go list -deps does not list the stream package; the check is not looking at the right build:\n%s", deps)
	}

	bin := filepath.Join(t.TempDir(), "dashboard")
	build := exec.Command(goBin, "build", "-trimpath", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	info, err := exec.Command(goBin, "version", "-m", bin).CombinedOutput()
	if err != nil {
		t.Fatalf("go version -m: %v\n%s", err, info)
	}
	if strings.Contains(string(info), "testauth") {
		t.Errorf("build info names testauth:\n%s", info)
	}
	syms, err := exec.Command(goBin, "tool", "nm", bin).CombinedOutput()
	if err != nil {
		t.Fatalf("go tool nm: %v\n%s", err, syms)
	}
	if strings.Contains(string(syms), "testauth") {
		t.Error("the binary holds testauth symbols")
	}
	if !strings.Contains(string(syms), "internal/stream.(*Handler).StreamAgentLogs") {
		t.Error("the symbol table lacks the stream handler; the check is not looking at the right binary")
	}
}

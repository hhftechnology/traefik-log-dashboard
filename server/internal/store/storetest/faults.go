package storetest

// Fault helpers shared by the engines' fault tests: a file manifest to
// prove a fault left data alone, a settable clock, and disposable
// containers for faults a test process can't make on its own host (a
// size-limited disk, a directory owned by another user, a read-only mount).
//
// Containers carry the label tld-v4-test and are removed when the test
// ends. Docker is required: like the PostgreSQL suite, these tests fail
// with instructions instead of skipping when it is missing.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// Image runs the fault helpers and the disposable PostgreSQL servers. It
// is the image scripts/postgres-test.sh pins; keep the two in step. Its
// Debian base also runs a test binary built on the host.
const Image = "postgres:19.0-trixie@sha256:a3b48114862b375a73475637947e96ac529f8833eb805f85e9b3c7257e5f03e8"

// Label marks every container these tests start.
const Label = "tld-v4-test"

// UnprivilegedUser is the user and group the helpers run as: the
// distroless "nonroot" IDs the images use.
const UnprivilegedUser = "65532:65532"

// RoleVar names the environment variable that turns a test binary into a
// helper. A package's TestMain calls Role first and, when it is set, runs
// that role instead of the tests.
const RoleVar = "TLD_TEST_FAULT_ROLE"

// Role returns the helper role this process was started for, or "".
func Role() string { return os.Getenv(RoleVar) }

// Clock is a settable clock for Options.Now, so two engines see the same
// times. Call Set before the store reads it.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// Set makes Now return t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// Now returns the time last set.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Manifest maps every regular file under dir, by its path relative to dir,
// to the SHA-256 of its content.
func Manifest(t testing.TB, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		m[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("manifest of %s: %v", dir, err)
	}
	return m
}

// SameManifest fails the test unless after holds every file of before
// with the same content. Files in after that are not in before must be
// named in added.
func SameManifest(t testing.TB, before, after map[string]string, added ...string) {
	t.Helper()
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if got, ok := after[k]; !ok {
			t.Errorf("%s was removed", k)
		} else if got != before[k] {
			t.Errorf("%s was modified", k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[k]; !ok && !slices.Contains(added, k) {
			t.Errorf("%s was created", k)
		}
	}
}

const dockerHowTo = "the fault tests start disposable containers labelled " + Label +
	": install Docker and let this user run it (CI runners have it). They are never skipped"

// Docker runs the docker command with args and returns its standard
// output. It fails the test when the command fails.
func Docker(t testing.TB, args ...string) string {
	t.Helper()
	out, err := docker(args...)
	if err != nil {
		t.Fatalf("docker %s: %v", strings.Join(args, " "), err)
	}
	return out
}

func docker(args ...string) (string, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return "", errors.New(dockerHowTo)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Container is a disposable container.
type Container struct {
	ID string
}

// Start runs a detached container from image with the docker run
// arguments runArgs and the command after the image, and removes it with
// its volumes when the test ends.
func Start(t testing.TB, runArgs []string, image string, command ...string) *Container {
	t.Helper()
	args := append([]string{"run", "-d", "--label", Label}, runArgs...)
	args = append(append(args, image), command...)
	return started(t, args)
}

func started(t testing.TB, args []string) *Container {
	t.Helper()
	id := strings.TrimSpace(Docker(t, args...))
	t.Cleanup(func() { _, _ = docker("rm", "-f", "-v", id) })
	return &Container{ID: id}
}

// Exec runs command in the container as user ("" means the image's user)
// and returns its output.
func (c *Container) Exec(t testing.TB, user string, command ...string) string {
	t.Helper()
	args := []string{"exec"}
	if user != "" {
		args = append(args, "--user", user)
	}
	return Docker(t, append(append(args, c.ID), command...)...)
}

// Port returns the 127.0.0.1 address published for the container's port,
// such as "127.0.0.1:32768".
func (c *Container) Port(t testing.TB, port string) string {
	t.Helper()
	out := Docker(t, "port", c.ID, port)
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "127.0.0.1:") {
			return line
		}
	}
	t.Fatalf("container %s publishes no 127.0.0.1 address for %s: %q", c.ID, port, out)
	return ""
}

// Logs returns the container's output so far.
func (c *Container) Logs() string {
	out, err := docker("logs", c.ID)
	if err != nil {
		return out + "\n" + err.Error()
	}
	return out
}

// Stop stops the container, giving it timeout to exit on SIGTERM.
func (c *Container) Stop(t testing.TB, timeout time.Duration) {
	t.Helper()
	Docker(t, "stop", "-t", fmt.Sprint(int(timeout.Seconds())), c.ID)
}

// Helper describes one run of this test binary inside a container.
type Helper struct {
	// Role is passed in RoleVar; the package's TestMain runs it.
	Role string
	// Setup is shell run as root before the helper starts, such as
	// creating a directory owned by another user.
	Setup string
	// RunArgs are extra docker run arguments: --tmpfs, -v, -e, -p.
	RunArgs []string
}

// RunHelper runs this test binary as UnprivilegedUser in a container of
// Image after h's setup, and returns its output. A helper that exits
// non-zero fails the test with that output.
func RunHelper(t testing.TB, h Helper) string {
	t.Helper()
	args, err := h.dockerArgs()
	if err != nil {
		t.Fatal(err)
	}
	out, err := docker(append([]string{"run", "--rm", "--network", "none"}, args...)...)
	if err != nil {
		t.Fatalf("helper %s: %v\n%s", h.Role, err, out)
	}
	return out
}

// StartHelper starts h detached and returns its container, kept until the
// test ends so its logs can be read after it stops.
func StartHelper(t testing.TB, h Helper) *Container {
	t.Helper()
	args, err := h.dockerArgs()
	if err != nil {
		t.Fatal(err)
	}
	return started(t, append([]string{"run", "-d"}, args...))
}

func (h Helper) dockerArgs() ([]string, error) {
	bin, err := os.Executable()
	if err == nil {
		bin, err = filepath.EvalSymlinks(bin)
	}
	if err != nil {
		return nil, fmt.Errorf("find the test binary: %w", err)
	}
	uid, gid, _ := strings.Cut(UnprivilegedUser, ":")
	script := "set -eu\n" + h.Setup + "\nexec setpriv --reuid=" + uid + " --regid=" + gid +
		" --clear-groups /t/test.bin -test.run='^$'"
	args := []string{"--label", Label, "--user", "0:0", "-v", bin + ":/t/test.bin:ro",
		"-e", RoleVar + "=" + h.Role, "--entrypoint", "/bin/sh"}
	args = append(args, h.RunArgs...)
	return append(args, Image, "-c", script), nil
}

// FailingStatement is the statement CutMigrations adds to stop a migration.
const FailingStatement = "SELECT injected_failure FROM tld_v4_no_such_table"

// Statements splits migration SQL into its statements, without comment
// lines. Migrations hold no semicolons inside statements.
func Statements(sql string) []string {
	var b strings.Builder
	for line := range strings.Lines(sql) {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			b.WriteString(line)
		}
	}
	var out []string
	for st := range strings.SplitSeq(b.String(), ";") {
		if st = strings.TrimSpace(st); st != "" {
			out = append(out, st)
		}
	}
	return out
}

// MigrationStatements returns the statements of migration version v in src.
func MigrationStatements(t testing.TB, src fs.FS, v int) []string {
	t.Helper()
	return Statements(string(migrationFile(t, src, v).Data))
}

func migrationFile(t testing.TB, src fs.FS, v int) *fstest.MapFile {
	t.Helper()
	names, err := fs.Glob(src, "migrations/*.sql")
	if err != nil || v < 1 || v > len(names) {
		t.Fatalf("migration %d of %v: %v", v, names, err)
	}
	slices.Sort(names)
	data, err := fs.ReadFile(src, names[v-1])
	if err != nil {
		t.Fatal(err)
	}
	return &fstest.MapFile{Data: data}
}

// CutMigrations returns migrations 1 to v of src, with migration v cut
// after its first k statements and ended with FailingStatement, so that
// applying it fails part way.
func CutMigrations(t testing.TB, src fs.FS, v, k int) fs.FS {
	t.Helper()
	names, err := fs.Glob(src, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	out := fstest.MapFS{}
	for i := 1; i < v; i++ {
		out[names[i-1]] = migrationFile(t, src, i)
	}
	sts := MigrationStatements(t, src, v)
	if k > len(sts) {
		t.Fatalf("migration %d has %d statements, not %d", v, len(sts), k)
	}
	body := strings.Join(append(slices.Clone(sts[:k]), FailingStatement), ";\n") + ";\n"
	out[names[v-1]] = &fstest.MapFile{Data: []byte(body)}
	return out
}

var created = regexp.MustCompile(`(?i)^CREATE\s+(?:UNIQUE\s+)?(?:TABLE|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*)`)

// CreatedNames returns the tables and indexes that statements create.
func CreatedNames(statements []string) []string {
	var out []string
	for _, st := range statements {
		if m := created.FindStringSubmatch(st); m != nil {
			out = append(out, strings.ToLower(m[1]))
		}
	}
	return out
}

// WaitPostgres waits until the PostgreSQL server in the container accepts
// TCP connections, or fails the test after a minute.
func (c *Container) WaitPostgres(t testing.TB) {
	t.Helper()
	for range 60 {
		if _, err := docker("exec", c.ID, "pg_isready", "-q", "-U", "postgres", "-h", "127.0.0.1"); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("PostgreSQL in %s did not start:\n%s", c.ID, c.Logs())
}

// DockerErr runs the docker command with args and returns its output and
// error, for a command that is expected to fail.
func DockerErr(args ...string) (string, error) { return docker(args...) }

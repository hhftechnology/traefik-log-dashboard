package statedir

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
)

var fixedNow = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

func clock() time.Time { return fixedNow }

func loadConfig(t *testing.T, vars map[string]string) config.Config {
	t.Helper()
	cfg, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return cfg
}

func openCfg(t *testing.T, cfg config.Config) (*State, error) {
	t.Helper()
	o := ForConfig(cfg)
	o.Now = clock
	return Open(context.Background(), o)
}

func readMarkerFile(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, MarkerName)) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	return b
}

// TestFreshStateBesideV3 starts the dashboard's init path next to v3 data
// in the three layouts v3 documented and checks that a v4 directory exists
// and that no v3 file changed in bytes, mode or modification time.
func TestFreshStateBesideV3(t *testing.T) {
	type layout struct {
		name  string
		build func(t *testing.T, base string) (vars map[string]string, roots []string, wantDir string)
	}
	layouts := []layout{
		{"readme shared data", func(t *testing.T, base string) (map[string]string, []string, string) {
			// One /data shared by both services.
			data := filepath.Join(base, "data")
			dashboardV3(t, data)
			agentV3(t, filepath.Join(data, ".position"))
			return map[string]string{"DATA_DIR": data}, []string{data}, filepath.Join(data, "v4", "dashboard")
		}},
		{"compose separate volumes", func(t *testing.T, base string) (map[string]string, []string, string) {
			dash := filepath.Join(base, "volumes", "dashboard-data")
			agent := filepath.Join(base, "data", "positions")
			dashboardV3(t, dash)
			agentV3(t, filepath.Join(agent, ".position"))
			return map[string]string{"DATA_DIR": dash}, []string{dash, agent}, filepath.Join(dash, "v4", "dashboard")
		}},
		{"kubernetes pvc behind a symlink", func(t *testing.T, base string) (map[string]string, []string, string) {
			// Volume mounts often reach the pod through symbolic links;
			// the state dir must resolve through them.
			pvc := filepath.Join(base, "pvc", "dashboard")
			dashboardV3(t, pvc)
			link := filepath.Join(base, "mnt-data")
			if err := os.Symlink(pvc, link); err != nil {
				t.Fatal(err)
			}
			return map[string]string{"DASHBOARD_DATA_DIR": link}, []string{pvc}, filepath.Join(pvc, "v4", "dashboard")
		}},
	}
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			base := t.TempDir()
			vars, roots, wantDir := l.build(t, base)
			before := manifest(t, roots...)

			st, err := openCfg(t, loadConfig(t, vars))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			t.Logf("resolved state dir %s, v3 files found %v", st.Dir, st.LegacyFound)
			wantReal, _ := filepath.EvalSymlinks(filepath.Dir(wantDir))
			if st.Dir != filepath.Join(wantReal, filepath.Base(wantDir)) {
				t.Errorf("state dir %s, want %s", st.Dir, wantDir)
			}
			fi, err := os.Stat(st.Dir)
			if err != nil || !fi.IsDir() || fi.Mode().Perm() != dirMode {
				t.Fatalf("state dir missing or wrong mode: %v %v", fi, err)
			}
			if !st.Created || !st.LegacyDetected() || st.LegacyDetectedAt() == nil || !st.LegacyDetectedAt().Equal(fixedNow) {
				t.Errorf("created %v legacy %v at %v, want a new marker that records v3 data now", st.Created, st.LegacyDetected(), st.LegacyDetectedAt())
			}
			if len(st.LegacyFound) != 3 {
				t.Errorf("found %v, want the database and its two side files", st.LegacyFound)
			}
			assertUnchanged(t, before, manifest(t, roots...))
		})
	}

	t.Run("no v3 data", func(t *testing.T) {
		data := t.TempDir()
		st, err := openCfg(t, loadConfig(t, map[string]string{"DATA_DIR": data}))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if st.LegacyDetected() || st.LegacyDetectedAt() != nil || st.Marker.LegacyDetected {
			t.Errorf("legacy reported on an empty volume: %+v", st.Marker)
		}
	})
}

// TestRestartPreservesV4 starts three times next to v3 data. The marker and
// a file written into the v4 directory survive, and only the first start
// counts as a new install.
func TestRestartPreservesV4(t *testing.T) {
	data := t.TempDir()
	dashboardV3(t, data)
	before := manifest(t, data)
	cfg := loadConfig(t, map[string]string{"DATA_DIR": data})

	first, err := openCfg(t, cfg)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	marker := readMarkerFile(t, first.Dir)
	sentinel := filepath.Join(first.Dir, "sentinel")
	if err := os.WriteFile(sentinel, []byte("v4 data"), 0o600); err != nil {
		t.Fatal(err)
	}

	for i := 2; i <= 3; i++ {
		st, err := openCfg(t, cfg)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if st.Created {
			t.Errorf("start %d created a new marker", i)
		}
		if st.Marker.InstallID != first.Marker.InstallID || !st.LegacyDetected() {
			t.Errorf("start %d marker %+v, want %+v", i, st.Marker, first.Marker)
		}
		if got := readMarkerFile(t, st.Dir); !bytes.Equal(got, marker) {
			t.Errorf("start %d rewrote the marker", i)
		}
		if got, err := os.ReadFile(sentinel); err != nil || string(got) != "v4 data" { //nolint:gosec // test temp dir
			t.Errorf("start %d lost the v4 file: %q %v", i, got, err)
		}
	}
	assertUnchanged(t, before, manifest(t, data))
}

// TestRejectAliasToLegacy gives the state dir every unsafe value and
// expects a ConfigError naming the setting, with nothing created and no v3
// file changed.
func TestRejectAliasToLegacy(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	dashboardV3(t, data)
	agentV3(t, filepath.Join(data, ".position"))
	if err := os.MkdirAll(filepath.Join(data, "v4", "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkToData := filepath.Join(base, "link-to-data")
	if err := os.Symlink(data, linkToData); err != nil {
		t.Fatal(err)
	}
	linkToAgent := filepath.Join(base, "link-to-agent")
	if err := os.Symlink(filepath.Join(data, "v4", "agent"), linkToAgent); err != nil {
		t.Fatal(err)
	}
	before := manifest(t, data)

	cases := map[string]string{
		"the data directory":                      data,
		"the data directory with a trailing dot":  data + "/.",
		"a parent of the data directory":          base,
		"the filesystem root":                     "/",
		"the database file":                       filepath.Join(data, "dashboard.db"),
		"the WAL file":                            filepath.Join(data, "dashboard.db-wal"),
		"a symlink to the data directory":         linkToData,
		"a path that climbs back to the data dir": filepath.Join(data, "v4", "..", "."),
		"the agent's v4 directory":                filepath.Join(data, "v4", "agent"),
		"inside the agent's v4 directory":         filepath.Join(data, "v4", "agent", "dashboard"),
		"a symlink to the agent's v4 directory":   linkToAgent,
		"a parent of the agent's v4 directory":    filepath.Join(data, "v4"),
	}
	for name, dir := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := loadConfig(t, map[string]string{"DATA_DIR": data, "DASHBOARD_STATE_DIR": dir})
			_, err := openCfg(t, cfg)
			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("Open(%s) = %v, want a ConfigError", dir, err)
			}
			if ce.Setting != SettingStateDir || !strings.Contains(err.Error(), SettingStateDir) {
				t.Errorf("error does not name %s: %v", SettingStateDir, err)
			}
			if _, err := os.Stat(filepath.Join(data, "v4", "dashboard")); err == nil {
				t.Error("a v4 dashboard directory was created")
			}
		})
	}
	assertUnchanged(t, before, manifest(t, data))

	t.Run("empty", func(t *testing.T) {
		_, err := Open(context.Background(), Options{Dir: " ", LegacyRoot: data})
		var ce *ConfigError
		if !errors.As(err, &ce) {
			t.Fatalf("Open with an empty dir = %v, want a ConfigError", err)
		}
	})
}

// TestConcurrentInitSingleWinner races starts on one directory, first as
// goroutines and then as separate processes. Exactly one writes the
// marker and all of them end up with the same install ID.
func TestConcurrentInitSingleWinner(t *testing.T) {
	t.Run("goroutines", func(t *testing.T) {
		data := t.TempDir()
		dashboardV3(t, data)
		cfg := loadConfig(t, map[string]string{"DATA_DIR": data})
		const n = 16
		var wg sync.WaitGroup
		states := make([]*State, n)
		errs := make([]error, n)
		start := make(chan struct{})
		for i := range n {
			wg.Go(func() {
				<-start
				states[i], errs[i] = Open(context.Background(), ForConfig(cfg))
			})
		}
		close(start)
		wg.Wait()
		created := 0
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("start %d: %v", i, errs[i])
			}
			if states[i].Created {
				created++
			}
			if states[i].Marker.InstallID != states[0].Marker.InstallID {
				t.Errorf("start %d install ID %s, start 0 %s", i, states[i].Marker.InstallID, states[0].Marker.InstallID)
			}
		}
		if created != 1 {
			t.Errorf("%d starts wrote the marker, want 1", created)
		}
	})

	t.Run("processes", func(t *testing.T) {
		data := t.TempDir()
		dashboardV3(t, data)
		before := manifest(t, data)
		gate := filepath.Join(t.TempDir(), "go")
		const n = 4
		cmds := make([]*exec.Cmd, n)
		outs := make([]*bytes.Buffer, n)
		for i := range n {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$") //nolint:gosec // re-runs this test binary
			cmd.Env = append(os.Environ(), "STATEDIR_HELPER=1", "STATEDIR_DATA="+data, "STATEDIR_GATE="+gate)
			outs[i] = &bytes.Buffer{}
			cmd.Stdout = outs[i]
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			cmds[i] = cmd
		}
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		created := 0
		ids := map[string]bool{}
		for i, cmd := range cmds {
			if err := cmd.Wait(); err != nil {
				t.Fatalf("process %d: %v\n%s", i, err, outs[i])
			}
			var r helperResult
			line := outs[i].String()
			if j := strings.Index(line, "{"); j >= 0 {
				line = line[j:]
			}
			if err := json.NewDecoder(strings.NewReader(line)).Decode(&r); err != nil {
				t.Fatalf("process %d output %q: %v", i, outs[i], err)
			}
			if r.Created {
				created++
			}
			ids[r.InstallID] = true
		}
		if created != 1 || len(ids) != 1 {
			t.Errorf("%d processes wrote the marker and %d install IDs were seen, want 1 and 1", created, len(ids))
		}
		assertUnchanged(t, before, manifest(t, data))
	})
}

type helperResult struct {
	Created   bool   `json:"created"`
	InstallID string `json:"install_id"`
}

// TestHelperProcess is one dashboard start in a child process for
// TestConcurrentInitSingleWinner. It does nothing in a normal run.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("STATEDIR_HELPER") != "1" {
		return
	}
	for {
		if _, err := os.Stat(os.Getenv("STATEDIR_GATE")); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cfg := loadConfig(t, map[string]string{"DATA_DIR": os.Getenv("STATEDIR_DATA")})
	st, err := Open(context.Background(), ForConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(helperResult{Created: st.Created, InstallID: st.Marker.InstallID})
	fmt.Println(string(out))
}

// TestReadOnlyStateFailsReadiness checks that a state directory that cannot
// be created or written gives an InitError, whose public text holds no
// path, and leaves the v3 files alone.
func TestReadOnlyStateFailsReadiness(t *testing.T) {
	t.Run("read-only parent", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions; CI and the non-root container run cover this case")
		}
		data := t.TempDir()
		dashboardV3(t, data)
		before := manifest(t, data)
		if err := os.Chmod(data, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(data, 0o755) })
		assertInitError(t, data)
		assertUnchanged(t, before, manifest(t, data))
	})
	t.Run("read-only state directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions; CI and the non-root container run cover this case")
		}
		data := t.TempDir()
		dir := filepath.Join(data, "v4", "dashboard")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		assertInitError(t, data)
	})
	t.Run("a file where the directory should be", func(t *testing.T) {
		// Works for any user, root included.
		data := t.TempDir()
		dashboardV3(t, data)
		writeV3(t, filepath.Join(data, "v4"), 10, 0o644)
		before := manifest(t, data)
		assertInitError(t, data)
		assertUnchanged(t, before, manifest(t, data))
	})
}

func assertInitError(t *testing.T, data string) {
	t.Helper()
	_, err := openCfg(t, loadConfig(t, map[string]string{"DATA_DIR": data}))
	var ie *InitError
	if !errors.As(err, &ie) {
		t.Fatalf("Open = %v, want an InitError", err)
	}
	msg := PublicMessage(err)
	if strings.Contains(msg, data) || !strings.HasPrefix(msg, "v4 state: ") {
		t.Errorf("public message %q shows a path or lacks the prefix", msg)
	}
	t.Logf("readiness message: %s", msg)
}

// TestCorruptMarkerNoReset puts a bad state.json in place and checks that
// Open fails with ErrCorruptMarker and leaves the file byte for byte.
func TestCorruptMarkerNoReset(t *testing.T) {
	cases := map[string]string{
		"not json":         "{{{",
		"empty":            "",
		"other service":    `{"format_version":1,"service":"agent","install_id":"0123456789abcdef0123456789abcdef","created_at":"2026-01-01T00:00:00Z"}`,
		"newer format":     `{"format_version":2,"service":"dashboard","install_id":"0123456789abcdef0123456789abcdef","created_at":"2026-01-01T00:00:00Z"}`,
		"no install id":    `{"format_version":1,"service":"dashboard","created_at":"2026-01-01T00:00:00Z"}`,
		"no creation time": `{"format_version":1,"service":"dashboard","install_id":"0123456789abcdef0123456789abcdef"}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			dir := filepath.Join(data, "v4", "dashboard")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, MarkerName)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			before := manifest(t, dir)
			for range 2 {
				_, err := openCfg(t, loadConfig(t, map[string]string{"DATA_DIR": data}))
				if !errors.Is(err, ErrCorruptMarker) {
					t.Fatalf("Open = %v, want ErrCorruptMarker", err)
				}
			}
			// The marker sits inside the v4 tree, so compare it directly.
			if got := readMarkerFile(t, dir); string(got) != content {
				t.Errorf("marker changed to %q", got)
			}
			after := manifest(t, dir)
			if after[path] != before[path] {
				t.Errorf("marker metadata changed: %+v -> %+v", before[path], after[path])
			}
		})
	}
}

// TestDistinctAgentAndDashboardDirs checks that the defaults keep the two
// services apart and that pointing the dashboard at the agent's directory
// is refused.
func TestDistinctAgentAndDashboardDirs(t *testing.T) {
	data := t.TempDir()
	cfg := loadConfig(t, map[string]string{"DATA_DIR": data})
	o := ForConfig(cfg)
	if o.Dir != filepath.Join(data, "v4", "dashboard") || len(o.Reserved) != 1 || o.Reserved[0] != filepath.Join(data, "v4", "agent") {
		t.Fatalf("options %+v", o)
	}
	if overlaps(o.Dir, o.Reserved[0]) {
		t.Fatal("default dashboard and agent directories overlap")
	}
	if _, err := Open(context.Background(), o); err != nil {
		t.Fatalf("Open: %v", err)
	}
	clash := loadConfig(t, map[string]string{"DATA_DIR": data, "DASHBOARD_STATE_DIR": filepath.Join(data, "v4", "agent")})
	var ce *ConfigError
	if _, err := Open(context.Background(), ForConfig(clash)); !errors.As(err, &ce) {
		t.Fatalf("Open on the agent's directory = %v, want a ConfigError", err)
	}
}

// TestLegacyDetectionUsesLstatOnly gives v3 names that cannot be opened: a
// dangling symlink and a file with no permissions. Detection still finds
// them, which shows it never opens them.
func TestLegacyDetectionUsesLstatOnly(t *testing.T) {
	data := t.TempDir()
	if err := os.Symlink(filepath.Join(data, "missing"), filepath.Join(data, "dashboard.db")); err != nil {
		t.Fatal(err)
	}
	writeV3(t, filepath.Join(data, "dashboard.db-wal"), 16, 0o000)
	got := detectLegacy(data)
	if len(got) != 2 {
		t.Fatalf("detectLegacy = %v, want the symlink and the WAL file", got)
	}
}

func TestLockTimeout(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lock(context.Background(), filepath.Join(dir, lockName))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, err = Open(context.Background(), Options{Dir: dir, Timeout: 50 * time.Millisecond})
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("Open while locked = %v, want ErrLockTimeout", err)
	}
}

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

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

var fixedNow = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

func clock() time.Time { return fixedNow }

// loadConfig runs the agent's own config.Load with vars set, so the tests
// cover how the state directory is derived from POSITION_FILE.
func loadConfig(t *testing.T, vars map[string]string) *config.Config {
	t.Helper()
	for _, k := range []string{"POSITION_FILE", "TRAEFIK_LOG_DASHBOARD_STATE_DIR", "TRAEFIK_LOG_DASHBOARD_ACCESS_PATH", "TRAEFIK_LOG_DASHBOARD_ERROR_PATH"} {
		t.Setenv(k, vars[k])
	}
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	return cfg
}

func openCfg(t *testing.T, cfg *config.Config) (*State, error) {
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

// TestFreshStateBesideV3 starts the agent's init path next to v3 data in
// the README, Compose and Kubernetes layouts and checks that its v4
// directory exists, that its positions go there and that no v3 file
// changed in bytes, mode or modification time.
func TestFreshStateBesideV3(t *testing.T) {
	type layout struct {
		name  string
		build func(t *testing.T, base string) (vars map[string]string, roots []string, wantDir string)
	}
	layouts := []layout{
		{"readme shared data", func(t *testing.T, base string) (map[string]string, []string, string) {
			data := filepath.Join(base, "data")
			dashboardV3(t, data)
			agentV3(t, filepath.Join(data, ".position"))
			return map[string]string{"POSITION_FILE": filepath.Join(data, ".position")}, []string{data}, filepath.Join(data, "v4", "agent")
		}},
		{"compose separate volumes", func(t *testing.T, base string) (map[string]string, []string, string) {
			positions := filepath.Join(base, "data", "positions")
			dash := filepath.Join(base, "volumes", "dashboard-data")
			agentV3(t, filepath.Join(positions, ".position"))
			dashboardV3(t, dash)
			return map[string]string{"POSITION_FILE": filepath.Join(positions, ".position")}, []string{positions, dash}, filepath.Join(positions, "v4", "agent")
		}},
		{"kubernetes custom position file", func(t *testing.T, base string) (map[string]string, []string, string) {
			pvc := filepath.Join(base, "pvc", "agent")
			pos := filepath.Join(pvc, "state", "positions.json")
			agentV3(t, pos)
			writeV3(t, filepath.Join(pvc, "lost+found", "x"), 4, 0o600)
			logs := filepath.Join(base, "logs")
			writeV3(t, filepath.Join(logs, "access.log"), 512, 0o444)
			return map[string]string{
				"POSITION_FILE":                     pos,
				"TRAEFIK_LOG_DASHBOARD_ACCESS_PATH": filepath.Join(logs, "access.log"),
				"TRAEFIK_LOG_DASHBOARD_ERROR_PATH":  filepath.Join(logs, "traefik.log"),
			}, []string{pvc, logs}, filepath.Join(pvc, "state", "v4", "agent")
		}},
	}
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			base := t.TempDir()
			vars, roots, wantDir := l.build(t, base)
			before := manifest(t, roots...)

			cfg := loadConfig(t, vars)
			if cfg.StateDir != wantDir || cfg.CheckpointFile != filepath.Join(wantDir, "checkpoints.json") {
				t.Fatalf("StateDir %s CheckpointFile %s, want them under %s", cfg.StateDir, cfg.CheckpointFile, wantDir)
			}
			st, err := openCfg(t, cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			t.Logf("resolved state dir %s, v3 files found %v", st.Dir, st.LegacyFound)
			if st.Dir != wantDir {
				t.Errorf("state dir %s, want %s", st.Dir, wantDir)
			}
			fi, err := os.Stat(st.Dir)
			if err != nil || !fi.IsDir() || fi.Mode().Perm() != dirMode {
				t.Fatalf("state dir missing or wrong mode: %v %v", fi, err)
			}
			if !st.Created || !st.LegacyDetected() || st.LegacyDetectedAt() == nil || len(st.LegacyFound) != 2 {
				t.Errorf("created %v legacy %v found %v, want a new marker that records both v3 files", st.Created, st.LegacyDetected(), st.LegacyFound)
			}
			assertUnchanged(t, before, manifest(t, roots...))
		})
	}
}

// TestRestartPreservesV4 starts three times next to a v3 position file. The
// marker and a file in the v4 directory survive, and only the first start
// is a new install.
func TestRestartPreservesV4(t *testing.T) {
	data := t.TempDir()
	agentV3(t, filepath.Join(data, ".position"))
	before := manifest(t, data)
	cfg := loadConfig(t, map[string]string{"POSITION_FILE": filepath.Join(data, ".position")})

	first, err := openCfg(t, cfg)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	marker := readMarkerFile(t, first.Dir)
	if err := os.WriteFile(cfg.CheckpointFile, []byte(`{"/logs/access.log":42}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 3; i++ {
		st, err := openCfg(t, cfg)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if st.Created || st.Marker.InstallID != first.Marker.InstallID || !st.LegacyDetected() {
			t.Errorf("start %d: created %v marker %+v", i, st.Created, st.Marker)
		}
		if got := readMarkerFile(t, st.Dir); !bytes.Equal(got, marker) {
			t.Errorf("start %d rewrote the marker", i)
		}
		if got, err := os.ReadFile(cfg.CheckpointFile); err != nil || string(got) != `{"/logs/access.log":42}` {
			t.Errorf("start %d lost the v4 checkpoints: %q %v", i, got, err)
		}
	}
	assertUnchanged(t, before, manifest(t, data))
}

// TestRejectAliasToLegacy gives the state dir every unsafe value and
// expects a ConfigError naming the setting, with no v3 file changed.
func TestRejectAliasToLegacy(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	pos := filepath.Join(data, ".position")
	agentV3(t, pos)
	logs := filepath.Join(base, "logs")
	writeV3(t, filepath.Join(logs, "access.log"), 64, 0o444)
	if err := os.MkdirAll(filepath.Join(data, "v4", "dashboard"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link-to-data")
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}
	before := manifest(t, data, logs)

	cases := map[string]string{
		"the position file's directory":          data,
		"a parent of it":                         base,
		"the position file":                      pos,
		"the position temp file":                 pos + ".tmp",
		"a symlink to the data directory":        link,
		"the dashboard's v4 directory":           filepath.Join(data, "v4", "dashboard"),
		"inside the dashboard's v4 directory":    filepath.Join(data, "v4", "dashboard", "agent"),
		"the log directory":                      logs,
		"inside the log directory":               filepath.Join(logs, "state"),
		"the access log itself":                  filepath.Join(logs, "access.log"),
		"a parent of the dashboard v4 directory": filepath.Join(data, "v4"),
	}
	for name, dir := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := loadConfig(t, map[string]string{
				"POSITION_FILE":                     pos,
				"TRAEFIK_LOG_DASHBOARD_STATE_DIR":   dir,
				"TRAEFIK_LOG_DASHBOARD_ACCESS_PATH": filepath.Join(logs, "access.log"),
				"TRAEFIK_LOG_DASHBOARD_ERROR_PATH":  logs,
			})
			_, err := openCfg(t, cfg)
			var ce *ConfigError
			if !errors.As(err, &ce) || !strings.Contains(err.Error(), SettingStateDir) {
				t.Fatalf("Open(%s) = %v, want a ConfigError naming %s", dir, err, SettingStateDir)
			}
			if _, err := os.Stat(filepath.Join(data, "v4", "agent")); err == nil {
				t.Error("a v4 agent directory was created")
			}
		})
	}
	assertUnchanged(t, before, manifest(t, data, logs))

	t.Run("relative setting", func(t *testing.T) {
		t.Setenv("TRAEFIK_LOG_DASHBOARD_STATE_DIR", "state")
		if err := config.Load().Validate(); err == nil || !strings.Contains(err.Error(), SettingStateDir) {
			t.Fatalf("Validate = %v, want an error naming %s", err, SettingStateDir)
		}
	})
}

// TestConcurrentInitSingleWinner races starts on one directory as
// goroutines and as separate processes.
func TestConcurrentInitSingleWinner(t *testing.T) {
	t.Run("goroutines", func(t *testing.T) {
		data := t.TempDir()
		agentV3(t, filepath.Join(data, ".position"))
		cfg := loadConfig(t, map[string]string{"POSITION_FILE": filepath.Join(data, ".position")})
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
				t.Errorf("start %d has a different install ID", i)
			}
		}
		if created != 1 {
			t.Errorf("%d starts wrote the marker, want 1", created)
		}
	})

	t.Run("processes", func(t *testing.T) {
		data := t.TempDir()
		agentV3(t, filepath.Join(data, ".position"))
		before := manifest(t, data)
		gate := filepath.Join(t.TempDir(), "go")
		const n = 4
		cmds := make([]*exec.Cmd, n)
		outs := make([]*bytes.Buffer, n)
		for i := range n {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$") //nolint:gosec // re-runs this test binary
			cmd.Env = append(os.Environ(), "STATEDIR_HELPER=1", "STATEDIR_GATE="+gate, "POSITION_FILE="+filepath.Join(data, ".position"))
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
			found := false
			for line := range strings.SplitSeq(outs[i].String(), "\n") {
				if strings.HasPrefix(line, "RESULT ") {
					if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "RESULT ")), &r); err != nil {
						t.Fatal(err)
					}
					found = true
				}
			}
			if !found {
				t.Fatalf("process %d printed no result:\n%s", i, outs[i])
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

// TestHelperProcess is one agent start in a child process for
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
	cfg := config.Load()
	st, err := Open(context.Background(), ForConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(helperResult{Created: st.Created, InstallID: st.Marker.InstallID})
	fmt.Println("RESULT " + string(out))
}

// TestReadOnlyStateFailsReadiness checks that a state directory that cannot
// be created or written stops the start with an InitError and leaves the
// v3 files alone.
func TestReadOnlyStateFailsReadiness(t *testing.T) {
	t.Run("read-only parent", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions; CI and the non-root container run cover this case")
		}
		data := t.TempDir()
		agentV3(t, filepath.Join(data, ".position"))
		before := manifest(t, data)
		if err := os.Chmod(data, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(data, 0o755) })
		assertInitError(t, data)
		assertUnchanged(t, before, manifest(t, data))
	})
	t.Run("a file where the directory should be", func(t *testing.T) {
		data := t.TempDir()
		agentV3(t, filepath.Join(data, ".position"))
		writeV3(t, filepath.Join(data, "v4"), 10, 0o644)
		before := manifest(t, data)
		assertInitError(t, data)
		assertUnchanged(t, before, manifest(t, data))
	})
}

func assertInitError(t *testing.T, data string) {
	t.Helper()
	_, err := openCfg(t, loadConfig(t, map[string]string{"POSITION_FILE": filepath.Join(data, ".position")}))
	var ie *InitError
	if !errors.As(err, &ie) {
		t.Fatalf("Open = %v, want an InitError", err)
	}
	if msg := PublicMessage(err); strings.Contains(msg, data) {
		t.Errorf("public message %q shows a path", msg)
	}
}

// TestCorruptMarkerNoReset checks that a bad state.json stops the start and
// is left byte for byte.
func TestCorruptMarkerNoReset(t *testing.T) {
	cases := map[string]string{
		"not json":         "[",
		"dashboard marker": `{"format_version":1,"service":"dashboard","install_id":"0123456789abcdef0123456789abcdef","created_at":"2026-01-01T00:00:00Z"}`,
		"newer format":     `{"format_version":9,"service":"agent","install_id":"0123456789abcdef0123456789abcdef","created_at":"2026-01-01T00:00:00Z"}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			dir := filepath.Join(data, "v4", "agent")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, MarkerName), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := loadConfig(t, map[string]string{"POSITION_FILE": filepath.Join(data, ".position")})
			for range 2 {
				if _, err := openCfg(t, cfg); !errors.Is(err, ErrCorruptMarker) {
					t.Fatalf("Open = %v, want ErrCorruptMarker", err)
				}
			}
			if got := readMarkerFile(t, dir); string(got) != content {
				t.Errorf("marker changed to %q", got)
			}
		})
	}
}

// TestDistinctAgentAndDashboardDirs checks that the agent's defaults never
// meet the dashboard's, and that v4 positions live apart from v3's file.
func TestDistinctAgentAndDashboardDirs(t *testing.T) {
	data := t.TempDir()
	cfg := loadConfig(t, map[string]string{"POSITION_FILE": filepath.Join(data, ".position")})
	o := ForConfig(cfg)
	dashboardDefault := filepath.Join(data, "v4", "dashboard")
	if o.Dir != filepath.Join(data, "v4", "agent") || o.Reserved[0] != dashboardDefault {
		t.Fatalf("options %+v", o)
	}
	if overlaps(o.Dir, dashboardDefault) {
		t.Fatal("default agent and dashboard directories overlap")
	}
	if _, err := Open(context.Background(), o); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if cfg.CheckpointFile == cfg.LegacyPositionFile || !strings.HasPrefix(cfg.CheckpointFile, o.Dir+string(filepath.Separator)) {
		t.Errorf("v4 positions %s must live in %s, away from v3 %s", cfg.CheckpointFile, o.Dir, cfg.LegacyPositionFile)
	}
}

// TestLegacyDetectionUsesLstatOnly gives v3 names that cannot be opened. A
// dangling symlink and an unreadable file are still found.
func TestLegacyDetectionUsesLstatOnly(t *testing.T) {
	data := t.TempDir()
	pos := filepath.Join(data, ".position")
	if err := os.Symlink(filepath.Join(data, "missing"), pos); err != nil {
		t.Fatal(err)
	}
	writeV3(t, pos+".tmp", 16, 0o000)
	if got := detectLegacy([]string{pos, pos + ".tmp", ""}); len(got) != 2 {
		t.Fatalf("detectLegacy = %v, want both files", got)
	}
}

func TestLockTimeout(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lock(context.Background(), filepath.Join(dir, lockName))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := Open(context.Background(), Options{Dir: dir, Timeout: 50 * time.Millisecond}); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("Open while locked = %v, want ErrLockTimeout", err)
	}
}

package model

// Characterization tests for the v3 terminal UI (T15.1). They freeze what the
// CLI renders today so later packets can prove what they change. Feature IDs
// come from the v4 feature register (F-CLI-0xx).
//
// Regenerate the golden files with:
//
//	go test ./internal/model -run Golden -update
//
// and review every changed file by eye before committing it.

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/testagent"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/ui/dashboard/cards"
	"github.com/muesli/termenv"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fixedClock is the "Last updated" time shown in every golden file.
var fixedClock = time.Date(2026, 1, 15, 12, 55, 0, 0, time.UTC)

var goldenSizes = []struct{ w, h int }{{80, 24}, {120, 40}, {200, 50}}

func TestMain(m *testing.M) {
	flag.Parse()
	// Plain output: no colour escapes, so golden files are stable text.
	lipgloss.SetColorProfile(termenv.Ascii)
	os.Exit(m.Run())
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "logs", "testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func fixtureLogs(t *testing.T, name string) []logs.TraefikLog {
	t.Helper()
	var body struct {
		Logs []logs.TraefikLog `json:"logs"`
	}
	if err := json.Unmarshal(readFixture(t, name), &body); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return body.Logs
}

// fixtureErrors decodes the v1 error page fixture into the CLI's records,
// oldest first, as the agent service returns them.
func fixtureErrors(t *testing.T) []logs.ErrorRecord {
	t.Helper()
	var page logs.PageV1[logs.ErrorRecordV1]
	if err := json.Unmarshal(readFixture(t, "v1/error-page.json"), &page); err != nil {
		t.Fatalf("decode v1/error-page.json: %v", err)
	}
	out := make([]logs.ErrorRecord, 0, len(page.Items))
	for i := len(page.Items) - 1; i >= 0; i-- {
		out = append(out, logs.FromErrorRecord(page.Items[i]))
	}
	return out
}

func fixtureSystem(t *testing.T) *logs.SystemStats {
	t.Helper()
	var s logs.SystemStats
	if err := json.Unmarshal(readFixture(t, "system.json"), &s); err != nil {
		t.Fatalf("decode system.json: %v", err)
	}
	return &s
}

func newTestAgent(t *testing.T) *testagent.Agent {
	t.Helper()
	a := testagent.New(testagent.Fixtures{
		Access: readFixture(t, "v1/access-page.json"),
		Error:  readFixture(t, "v1/error-page.json"),
		System: readFixture(t, "v1/system.json"),
		Status: readFixture(t, "v1/status.json"),
	})
	t.Cleanup(a.Close)
	return a
}

func testConfig(agentURL string) *config.Config {
	return &config.Config{
		AgentURL:         agentURL,
		AuthToken:        "synthetic-test-token",
		AccessLogPath:    "/var/log/traefik/access.log",
		ErrorLogPath:     "/var/log/traefik/traefik.log",
		RefreshInterval:  10 * time.Millisecond,
		MaxLogs:          1000,
		SystemMonitoring: true,
	}
}

// step feeds one message to the model and returns the new model and command.
func step(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	nm, ok := next.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want model.Model", next)
	}
	return nm, cmd
}

// loadedModel is a model sized w×h that has received the synthetic data.
func loadedModel(t *testing.T, w, h int) Model {
	t.Helper()
	access := fixtureLogs(t, "access.json")
	m := NewModel(testConfig("http://agent.example.test"))
	m, _ = step(t, m, tea.WindowSizeMsg{Width: w, Height: h})
	m, _ = step(t, m, dataMsg{
		accessLogs:  access,
		errorLogs:   fixtureErrors(t),
		metrics:     logs.CalculateMetrics(access),
		systemStats: fixtureSystem(t),
	})
	m.lastUpdate = fixedClock
	return m
}

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden %s missing (run with -update and review it): %v", name, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from golden file\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

// TestDashboardViewGolden covers F-CLI-009..011, F-CLI-017..026, F-CLI-033
// and F-CLI-034: the three views at narrow, medium and wide terminal sizes.
func TestDashboardViewGolden(t *testing.T) {
	views := []struct {
		name string
		key  string
	}{{"dashboard", "1"}, {"access", "2"}, {"errors", "3"}}
	for _, size := range goldenSizes {
		for _, v := range views {
			name := fmt.Sprintf("%s-%dx%d.txt", v.name, size.w, size.h)
			t.Run(name, func(t *testing.T) {
				m := loadedModel(t, size.w, size.h)
				m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(v.key)})
				assertGolden(t, name, m.View())
			})
		}
	}
}

// TestStartupViewGolden records the loading state before the first fetch
// returns (F-CLI-017, F-CLI-019).
func TestStartupViewGolden(t *testing.T) {
	m := NewModel(testConfig("http://agent.example.test"))
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.lastUpdate = fixedClock
	assertGolden(t, "startup-80x24.txt", m.View())
}

// TestUnwiredCardsGolden records cards that exist in the code but that no
// view renders today: routers (F-CLI-028), recent errors and error summary
// (F-CLI-029), timeline (F-CLI-030), and the card package's own system and
// system health cards (F-CLI-026, F-CLI-027).
func TestUnwiredCardsGolden(t *testing.T) {
	access := fixtureLogs(t, "access.json")
	errs := fixtureLogs(t, "error.json")
	metrics := logs.CalculateMetrics(access)
	sys := fixtureSystem(t)
	cardStats := &cards.SystemStats{
		CPU:    cards.CPUStats{UsagePercent: sys.CPU.UsagePercent, Cores: sys.CPU.Cores},
		Memory: cards.MemoryStats{Total: sys.Memory.Total, Used: sys.Memory.Used, UsedPercent: sys.Memory.UsedPercent},
		Disk:   cards.DiskStats{Total: sys.Disk.Total, Used: sys.Disk.Used, UsedPercent: sys.Disk.UsedPercent},
	}
	for _, size := range goldenSizes {
		name := fmt.Sprintf("cards-%d.txt", size.w)
		t.Run(name, func(t *testing.T) {
			sections := []struct{ title, body string }{
				{"RenderRouters", cards.RenderRouters(metrics.TopRouters, size.w)},
				{"RenderErrors", cards.RenderErrors(errs, size.w)},
				{"RenderErrorSummary", cards.RenderErrorSummary(metrics, size.w)},
				{"RenderTimeline", cards.RenderTimeline(access, metrics, size.w)},
				{"RenderSystemStats", cards.RenderSystemStats(cardStats, size.w)},
				{"RenderSystemHealth", cards.RenderSystemHealth(cardStats, size.w)},
			}
			var b strings.Builder
			for _, s := range sections {
				fmt.Fprintf(&b, "=== %s (width %d)\n%s\n", s.title, size.w, s.body)
			}
			assertGolden(t, name, b.String())
		})
	}
}

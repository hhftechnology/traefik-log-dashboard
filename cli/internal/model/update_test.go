package model

// Characterization tests for v3 key handling, fetching and termination
// (T15.1). Tests named after a defect pin today's behavior on purpose; the
// packet that fixes the defect flips them.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/testagent"
)

func runeKey(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// fetch runs the model's fetch command and returns its message.
func fetch(t *testing.T, m Model) tea.Msg {
	t.Helper()
	return m.fetchData()()
}

// batchCmds runs a tea.Batch command and returns the commands it holds.
func batchCmds(t *testing.T, cmd tea.Cmd) []tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a command, got nil")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("expected a batch command")
	}
	return batch
}

// TestQuitReturnsTeaQuit covers F-CLI-006: q and ctrl+c quit at once.
func TestQuitReturnsTeaQuit(t *testing.T) {
	for _, key := range []tea.KeyMsg{runeKey("q"), {Type: tea.KeyCtrlC}} {
		t.Run(key.String(), func(t *testing.T) {
			m, cmd := step(t, loadedModel(t, 80, 24), key)
			if cmd == nil {
				t.Fatal("no command returned")
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatal("command is not tea.Quit")
			}
			if !m.quitting {
				t.Error("model not marked as quitting")
			}
			if got := m.View(); got != "Goodbye!\n" {
				t.Errorf("View after quit = %q", got)
			}
		})
	}
}

// TestKeyNavigation covers F-CLI-007..016: every key handled by
// handleKeyPress, including selection bounds on empty lists.
func TestKeyNavigation(t *testing.T) {
	agent := newTestAgent(t)
	key := map[string]tea.KeyMsg{
		"up": {Type: tea.KeyUp}, "down": {Type: tea.KeyDown},
		"home": {Type: tea.KeyHome}, "end": {Type: tea.KeyEnd}, "tab": {Type: tea.KeyTab},
	}
	press := func(t *testing.T, m Model, k string) (Model, tea.Cmd) {
		t.Helper()
		if km, ok := key[k]; ok {
			return step(t, m, km)
		}
		return step(t, m, runeKey(k))
	}

	t.Run("views 1 2 3", func(t *testing.T) {
		m := loadedModel(t, 80, 24)
		for _, tc := range []struct {
			k    string
			want ViewMode
		}{{"2", AccessLogsView}, {"3", ErrorLogsView}, {"1", DashboardView}} {
			m.selectedIndex = 4
			var cmd tea.Cmd
			m, cmd = press(t, m, tc.k)
			if m.currentView != tc.want || cmd != nil {
				t.Errorf("key %s: view %d cmd %v, want view %d and no command", tc.k, m.currentView, cmd != nil, tc.want)
			}
			// 2 and 3 reset the selection; 1 keeps it.
			wantSel := 0
			if tc.k == "1" {
				wantSel = 4
			}
			if m.selectedIndex != wantSel {
				t.Errorf("key %s: selection %d, want %d", tc.k, m.selectedIndex, wantSel)
			}
		}
	})

	t.Run("tab cycles activeTab without changing the view", func(t *testing.T) {
		m := loadedModel(t, 80, 24)
		for _, want := range []int{1, 2, 0} {
			m, _ = press(t, m, "tab")
			if m.activeTab != want || m.currentView != DashboardView {
				t.Errorf("tab: activeTab %d view %d, want %d and dashboard", m.activeTab, m.currentView, want)
			}
		}
	})

	for _, view := range []struct {
		name string
		key  string
		n    int
	}{{"access", "2", 102}, {"errors", "3", 5}} {
		t.Run("selection bounds in "+view.name, func(t *testing.T) {
			m, _ := press(t, loadedModel(t, 80, 24), view.key)
			for _, k := range []string{"up", "k"} {
				if m, _ = press(t, m, k); m.selectedIndex != 0 {
					t.Errorf("%s at top: selection %d", k, m.selectedIndex)
				}
			}
			m, _ = press(t, m, "down")
			m, _ = press(t, m, "j")
			if m.selectedIndex != 2 {
				t.Errorf("down, j: selection %d, want 2", m.selectedIndex)
			}
			for _, k := range []string{"end", "G"} {
				m.selectedIndex = 0
				if m, _ = press(t, m, k); m.selectedIndex != view.n-1 {
					t.Errorf("%s: selection %d, want %d", k, m.selectedIndex, view.n-1)
				}
			}
			if m, _ = press(t, m, "down"); m.selectedIndex != view.n-1 {
				t.Errorf("down at bottom: selection %d", m.selectedIndex)
			}
			m, _ = press(t, m, "up")
			m, _ = press(t, m, "k")
			if m.selectedIndex != view.n-3 {
				t.Errorf("up, k: selection %d, want %d", m.selectedIndex, view.n-3)
			}
			for _, k := range []string{"home", "g"} {
				m.selectedIndex = 3
				if m, _ = press(t, m, k); m.selectedIndex != 0 {
					t.Errorf("%s: selection %d", k, m.selectedIndex)
				}
			}
		})
	}

	t.Run("empty lists: end and G leave selection at -1", func(t *testing.T) {
		m := NewModel(testConfig(agent.URL))
		m, _ = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		for _, v := range []string{"2", "3"} {
			m, _ = press(t, m, v)
			for _, k := range []string{"down", "j"} {
				if m, _ = press(t, m, k); m.selectedIndex != 0 {
					t.Errorf("view %s %s on empty list: selection %d", v, k, m.selectedIndex)
				}
			}
			for _, k := range []string{"end", "G"} {
				m.selectedIndex = 0
				if m, _ = press(t, m, k); m.selectedIndex != -1 {
					t.Errorf("view %s %s on empty list: selection %d, v3 gives -1", v, k, m.selectedIndex)
				}
			}
			if !strings.Contains(m.View(), "No ") {
				t.Errorf("view %s: empty-list message missing", v)
			}
		}
	})

	t.Run("dashboard: movement keys keep selection at 0", func(t *testing.T) {
		m := loadedModel(t, 80, 24)
		for _, k := range []string{"down", "j", "end", "G", "up", "k", "home", "g"} {
			if m, _ = press(t, m, k); m.selectedIndex != 0 {
				t.Errorf("%s on dashboard: selection %d", k, m.selectedIndex)
			}
		}
	})

	t.Run("r refreshes from the agent", func(t *testing.T) {
		agent.Reset()
		m := loadedModel(t, 80, 24)
		m.cfg.AgentURL = agent.URL
		m, cmd := press(t, m, "r")
		if !m.loading || cmd == nil {
			t.Fatalf("r: loading %v, command %v", m.loading, cmd != nil)
		}
		if _, ok := cmd().(dataMsg); !ok {
			t.Fatal("r: fetch did not return data")
		}
		if n := len(agent.Requests()); n != 3 {
			t.Errorf("r: %d agent requests, want 3", n)
		}
	})

	t.Run("d toggles demo data on, then fetches on the way off", func(t *testing.T) {
		agent.Reset()
		m := loadedModel(t, 80, 24)
		m.cfg.AgentURL = agent.URL
		errorsBefore := len(m.errorLogs)
		m, cmd := press(t, m, "d")
		if !m.cfg.DemoMode || cmd != nil {
			t.Fatalf("d on: demo %v, command %v", m.cfg.DemoMode, cmd != nil)
		}
		if len(m.accessLogs) != 100 || m.metrics == nil || m.metrics.TotalRequests != 100 {
			t.Errorf("d on: %d demo logs, want 100 with metrics", len(m.accessLogs))
		}
		if m.accessLogs[0].RequestHost != "example.com" {
			t.Errorf("d on: access logs are not demo data")
		}
		if len(m.errorLogs) != errorsBefore || m.systemStats == nil {
			t.Errorf("d on: error logs or system stats replaced; v3 keeps them")
		}
		if len(agent.Requests()) != 0 {
			t.Errorf("d on: called the agent")
		}
		m, cmd = press(t, m, "d")
		if m.cfg.DemoMode || !m.loading || cmd == nil {
			t.Fatalf("d off: demo %v loading %v command %v", m.cfg.DemoMode, m.loading, cmd != nil)
		}
		if _, ok := cmd().(dataMsg); !ok {
			t.Fatal("d off: fetch did not return data")
		}
	})

	t.Run("other keys do nothing", func(t *testing.T) {
		m := loadedModel(t, 80, 24)
		next, cmd := press(t, m, "x")
		if cmd != nil || next.currentView != m.currentView || next.selectedIndex != m.selectedIndex {
			t.Error("unbound key changed the model")
		}
	})
}

// TestLiveFetchAgainstTestAgent covers F-CLI-035..037: request paths, the
// lines query (MAX_LOGS for access, a fixed 100 for errors) and the bearer
// header. The CLI never calls /api/logs/status.
func TestLiveFetchAgainstTestAgent(t *testing.T) {
	agent := newTestAgent(t)
	cfg := testConfig(agent.URL)
	cfg.MaxLogs = 250
	m := NewModel(cfg)

	msg, ok := fetch(t, m).(dataMsg)
	if !ok {
		t.Fatal("fetch did not return data")
	}
	if len(msg.accessLogs) != 102 || len(msg.errorLogs) != 5 || msg.systemStats == nil || msg.metrics.TotalRequests != 102 {
		t.Errorf("data: %d access, %d error, system %v", len(msg.accessLogs), len(msg.errorLogs), msg.systemStats != nil)
	}
	want := []testagent.Request{
		{Path: "/api/logs/access", Query: "lines=250", Authorization: "Bearer synthetic-test-token"},
		{Path: "/api/logs/error", Query: "lines=100", Authorization: "Bearer synthetic-test-token"},
		{Path: "/api/system/resources", Query: "", Authorization: "Bearer synthetic-test-token"},
	}
	assertRequests(t, agent.Requests(), want)

	t.Run("no token, no system monitoring", func(t *testing.T) {
		agent.Reset()
		cfg := testConfig(agent.URL)
		cfg.AuthToken = ""
		cfg.SystemMonitoring = false
		msg, ok := fetch(t, NewModel(cfg)).(dataMsg)
		if !ok || msg.systemStats != nil {
			t.Fatalf("fetch: data %v, system %v", ok, msg.systemStats != nil)
		}
		assertRequests(t, agent.Requests(), []testagent.Request{
			{Path: "/api/logs/access", Query: "lines=1000"},
			{Path: "/api/logs/error", Query: "lines=100"},
		})
	})
}

func assertRequests(t *testing.T, got, want []testagent.Request) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("agent got %d requests %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestRevokedTokenShowsError records the v3 baseline that T15.2 changes
// (F-CLI-038, F-CLI-039): a 401 makes the header say Disconnected and the
// dashboard show the agent's message, earlier data stays in the log views,
// and polling goes on with one failed request per tick.
func TestRevokedTokenShowsError(t *testing.T) {
	agent := newTestAgent(t)
	m := loadedModel(t, 80, 24)
	m.cfg.AgentURL = agent.URL
	agent.SetUnauthorized(true)

	msg := fetch(t, m)
	em, ok := msg.(errMsg)
	if !ok {
		t.Fatalf("fetch returned %T, want errMsg", msg)
	}
	if got, want := em.err.Error(), "agent returned status 401: unauthorized: invalid token\n"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	m, cmd := step(t, m, msg)
	if cmd != nil {
		t.Error("errMsg returned a command; v3 returns none")
	}
	m.lastUpdate = fixedClock
	assertGolden(t, "revoked-80x24.txt", m.View())

	// The access view keeps the last good data under a Disconnected header.
	av, _ := step(t, m, runeKey("2"))
	view := av.View()
	if !strings.Contains(view, "Disconnected") || !strings.Contains(view, "Access Logs (102)") {
		t.Errorf("access view after 401 does not keep stale data:\n%s", view)
	}

	// Polling continues: each tick fetches again (one request, which fails
	// at the first call) and schedules the next tick.
	agent.Reset()
	for i := 1; i <= 3; i++ {
		var cmd tea.Cmd
		m, cmd = step(t, m, tickMsg{})
		cmds := batchCmds(t, cmd)
		if len(cmds) != 2 {
			t.Fatalf("tick %d: %d commands, want fetch and next tick", i, len(cmds))
		}
		m, _ = step(t, m, cmds[0]())
		if m.err == nil {
			t.Fatalf("tick %d: error cleared", i)
		}
		if n := len(agent.Requests()); n != i {
			t.Errorf("tick %d: %d agent requests in total, want %d", i, n, i)
		}
		if _, ok := cmds[1]().(tickMsg); !ok {
			t.Errorf("tick %d: second command is not the next tick", i)
		}
	}
}

// TestDemoFlagStillCallsAgent pins a v3 defect (F-CLI-002, F-CLI-041):
// --demo sets cfg.DemoMode, but fetchData ignores it and calls the agent, so
// demo data appears only after pressing d. T15.3 flips this test.
func TestDemoFlagStillCallsAgent(t *testing.T) {
	agent := newTestAgent(t)
	cfg := testConfig(agent.URL)
	cfg.DemoMode = true
	m := NewModel(cfg)

	if cmds := batchCmds(t, m.Init()); len(cmds) != 2 {
		t.Fatalf("Init: %d commands, want fetch and tick", len(cmds))
	}
	msg, ok := fetch(t, m).(dataMsg)
	if !ok {
		t.Fatal("fetch did not return data")
	}
	if len(agent.Requests()) != 3 {
		t.Errorf("demo mode made %d agent requests, v3 makes 3", len(agent.Requests()))
	}
	if msg.accessLogs[0].RequestHost != "app.example.test" {
		t.Errorf("demo mode returned %q logs, v3 returns the agent's", msg.accessLogs[0].RequestHost)
	}

	agent.SetUnauthorized(true)
	if _, ok := fetch(t, m).(errMsg); !ok {
		t.Error("demo mode hid an agent error; v3 shows it")
	}
}

// TestFileFlagIsIgnored pins a v3 defect (F-CLI-003, F-CLI-041): --file sets
// cfg.AccessLogPath, but nothing reads it; the data still comes from the
// agent. T15.3 flips this test.
func TestFileFlagIsIgnored(t *testing.T) {
	agent := newTestAgent(t)
	path := filepath.Join(t.TempDir(), "access.log")
	line := `{"ClientHost":"192.0.2.99","DownstreamStatus":200,"RequestMethod":"GET","RequestPath":"/from-file","StartUTC":"2026-01-15T12:00:00Z"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(agent.URL)
	cfg.AccessLogPath = path
	msg, ok := fetch(t, NewModel(cfg)).(dataMsg)
	if !ok {
		t.Fatal("fetch did not return data")
	}
	for _, l := range msg.accessLogs {
		if l.RequestPath == "/from-file" {
			t.Fatal("log file was read; v3 ignores it")
		}
	}
	if len(msg.accessLogs) != 102 || len(agent.Requests()) != 3 {
		t.Errorf("got %d logs from %d agent requests, v3 uses the agent", len(msg.accessLogs), len(agent.Requests()))
	}
}

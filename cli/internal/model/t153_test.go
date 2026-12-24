package model

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

// TestViewBeforeWindowSize: data can arrive before the terminal reports
// its size (T15.2 found a panic in the cards at width 0). The view then
// renders without the dashboard, and every small size renders too.
func TestViewBeforeWindowSize(t *testing.T) {
	access := fixtureLogs(t, "access.json")
	data := dataMsg{accessLogs: access, errorLogs: fixtureErrors(t), metrics: logs.CalculateMetrics(access), systemStats: fixtureSystem(t)}

	m := NewModel(testConfig("http://agent.example.test"))
	m, _ = step(t, m, data)
	for _, k := range []string{"1", "2", "3"} {
		v, _ := pressKey(t, m, k)
		if got := v.View(); got != "Traefik Log Dashboard CLI\n" {
			t.Errorf("view %s before a size: %q", k, got)
		}
	}
	for w := 0; w <= 40; w += 5 {
		for h := 0; h <= 12; h += 3 {
			s, _ := step(t, m, tea.WindowSizeMsg{Width: w, Height: h})
			for _, k := range []string{"1", "2", "3"} {
				v, _ := pressKey(t, s, k)
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Errorf("view %s at %dx%d panicked: %v", k, w, h, r)
						}
					}()
					_ = v.View()
				}()
			}
		}
	}
}

// TestAccessViewMissingValues: a record with no status or duration shows a
// dash, not 0.
func TestAccessViewMissingValues(t *testing.T) {
	recs := []logs.TraefikLog{{RequestMethod: "GET", RequestPath: "/no-values", ClientHost: "192.0.2.5", StatusMissing: true, DurationMissing: true}}
	m := NewModel(testConfig("http://agent.example.test"))
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	m, _ = step(t, m, dataMsg{accessLogs: recs, metrics: logs.CalculateMetrics(recs)})
	m, _ = pressKey(t, m, "2")
	view := m.View()
	if !strings.Contains(view, "GET /no-values 192.0.2.5 - -") {
		t.Errorf("access view:\n%s", view)
	}
	if strings.Contains(view, " 0 0ms") {
		t.Error("missing values shown as 0")
	}
}

// TestPeriodKey covers F-CLI-042: p cycles the periods, asks the agent for
// the chosen one, shows it in the header, and drops data fetched for the
// previous period.
func TestPeriodKey(t *testing.T) {
	agent := newTestAgent(t)
	m := pointAt(t, loadedModel(t, 120, 40), agent.URL)
	stale := fetch(t, m) // started before the period changes

	agent.Reset()
	m, cmd := pressKey(t, m, "p")
	if m.period != 1 || cmd == nil || !m.loading {
		t.Fatalf("p: period %d, command %v, loading %v", m.period, cmd != nil, m.loading)
	}
	if !strings.Contains(m.View(), "Period: last hour") {
		t.Errorf("header does not show the period:\n%s", m.View())
	}
	fresh := cmd()
	reqs := agent.Requests()
	if len(reqs) != 3 || !strings.Contains(reqs[0].Query, "from=") || strings.Contains(reqs[0].Query, "from=1970") || strings.Contains(reqs[0].Query, "to=") {
		t.Errorf("requests for the last hour: %+v", reqs)
	}

	// The fetch from before p returns late: it is dropped.
	m.polling = true
	before := m.accessLogs
	m, _ = step(t, m, stale)
	if m.polling || len(m.accessLogs) != len(before) || !m.loading {
		t.Error("data fetched for the previous period was shown")
	}
	m, _ = step(t, m, fresh)
	if m.loading {
		t.Error("data for the new period was not taken")
	}

	// p cycles back to every record after the last preset.
	for i := 0; i < 20 && m.period != 0; i++ {
		m.polling = false
		m, _ = pressKey(t, m, "p")
	}
	if m.period != 0 || strings.Contains(m.View(), "Period:") {
		t.Errorf("p did not cycle back to every record (period %d)", m.period)
	}
}

// TestDemoToggleDropsAgentData: data an agent fetch brings back after d
// switched to demo data does not replace the demo data.
func TestDemoToggleDropsAgentData(t *testing.T) {
	agent := newTestAgent(t)
	m := pointAt(t, loadedModel(t, 80, 24), agent.URL)
	inFlight := fetch(t, m)
	m.polling = true
	m, _ = pressKey(t, m, "d")
	m, _ = step(t, m, inFlight)
	if m.accessLogs[0].RequestHost != "example.com" || len(m.accessLogs) != demoRecords {
		t.Error("agent data replaced the demo data")
	}
	// The next tick reads demo data and still makes no agent request.
	agent.Reset()
	m, cmd := step(t, m, tickMsg{})
	for _, c := range batchCmds(t, cmd) {
		if msg, ok := c().(dataMsg); ok {
			m, _ = step(t, m, msg)
		}
	}
	if n := len(agent.Requests()); n != 0 || m.accessLogs[0].RequestHost != "example.com" {
		t.Errorf("demo tick: %d agent requests", n)
	}
}

// TestErrorViewFormat covers F-CLI-034 on the v1 records: time, level,
// component and message, fitted to the width.
func TestErrorViewFormat(t *testing.T) {
	for _, tc := range []struct {
		rec  logs.ErrorRecord
		want string
	}{
		{logs.ErrorRecord{Time: "2026-01-15T12:50:00.000Z", Level: "error", Message: "boom", Source: "svc@docker"}, "12:50:00 ERROR   svc@docker: boom"},
		{logs.ErrorRecord{Time: "bad", Level: "", Message: "multi\nline\tmessage"}, "??:??:?? UNKNOWN multi line message"},
	} {
		if got := formatErrorLogLine(tc.rec, 120); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	long := logs.ErrorRecord{Time: "2026-01-15T12:50:00Z", Level: "warn", Message: strings.Repeat("x", 300)}
	if got := formatErrorLogLine(long, 80); len(got) > 80 {
		t.Errorf("line of %d characters at width 80: %s", len(got), fmt.Sprint(got))
	}
}

// TestNarrowFrameDoesNotLeak: the cards used to set widths on shared
// styles (lipgloss styles share their rules), so after one narrow frame
// the next wide one drew card titles one letter wide. A narrow frame now
// leaves the next frame as it would be on its own.
func TestNarrowFrameDoesNotLeak(t *testing.T) {
	want, _ := pressKey(t, loadedModel(t, 80, 24), "1")
	clean := want.View()
	narrow, _ := step(t, loadedModel(t, 80, 24), tea.WindowSizeMsg{Width: 15, Height: 3})
	_ = narrow.View()
	again, _ := pressKey(t, loadedModel(t, 80, 24), "1")
	if got := again.View(); got != clean {
		t.Errorf("an 80x24 frame after a 15x3 one differs:\n%s", got)
	}
}

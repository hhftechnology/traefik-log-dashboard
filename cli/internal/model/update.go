package model

import (
	"errors"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs/period"
)

// Messages

type tickMsg time.Time

type dataMsg struct {
	accessLogs  []logs.TraefikLog
	errorLogs   []logs.ErrorRecord
	metrics     *logs.Metrics
	systemStats *logs.SystemStats

	handshakeDone bool // the pending handshake passed
	systemDenied  bool // the token lacks the system scope
	gen           int  // the model's gen when the fetch started
}

type errMsg struct {
	err error
	gen int
}

// incompatibleMsg reports an agent this CLI can't work with.
type incompatibleMsg struct {
	err error
}

// Update handles messages and updates the model
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyMsg:
		return m.handleKeyPress(msg)

	case tickMsg:
		// Auto-refresh data. Polling stops for good once the token is
		// refused, and a fetch still in flight is not doubled.
		if m.rejected || m.fatal != nil {
			return m, nil
		}
		if m.polling {
			return m, m.tick()
		}
		m.polling = true
		return m, tea.Batch(
			m.fetchData(),
			m.tick(),
		)

	case dataMsg:
		m.polling = false
		if msg.gen != m.gen {
			// Fetched before the source or the period changed: the next
			// tick fetches again.
			return m, nil
		}
		if msg.handshakeDone {
			m.handshakePending = false
		}
		if msg.systemDenied {
			m.systemDenied = true
		}
		m.accessLogs = msg.accessLogs
		m.errorLogs = msg.errorLogs
		m.metrics = msg.metrics
		m.systemStats = msg.systemStats
		m.loading = false
		m.err = nil
		m.lastUpdate = time.Now()
		return m, nil

	case errMsg:
		m.polling = false
		if msg.gen != m.gen && !errors.Is(msg.err, agentclient.ErrCredentialRejected) {
			return m, nil
		}
		m.err = msg.err
		m.loading = false
		if errors.Is(msg.err, agentclient.ErrCredentialRejected) {
			m.rejected = true
		}
		return m, nil

	case incompatibleMsg:
		m.polling = false
		m.fatal = msg.err
		m.quitting = true
		m.cancel()
		return m, tea.Quit
	}

	return m, nil
}

// handleKeyPress handles keyboard input
func (m Model) handleKeyPress(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		m.cancel()
		return m, tea.Quit

	case "r":
		// Refresh data, unless a fetch is in flight or the token was
		// refused.
		if m.rejected || m.polling {
			return m, nil
		}
		m.loading = true
		m.polling = true
		return m, m.fetchData()

	case "p":
		// Cycle the period. Data from before the change is dropped; the
		// new period is fetched now, or by the next tick when a fetch is
		// in flight.
		m.period = (m.period + 1) % len(period.Presets)
		m.gen++
		if m.rejected {
			return m, nil
		}
		m.loading = true
		if m.polling {
			return m, nil
		}
		m.polling = true
		return m, m.fetchData()

	case "tab":
		// Cycle through tabs
		m.activeTab = (m.activeTab + 1) % 3
		return m, nil

	case "1":
		m.currentView = DashboardView
		return m, nil

	case "2":
		m.currentView = AccessLogsView
		m.selectedIndex = 0
		return m, nil

	case "3":
		m.currentView = ErrorLogsView
		m.selectedIndex = 0
		return m, nil

	case "up", "k":
		if m.selectedIndex > 0 {
			m.selectedIndex--
		}
		return m, nil

	case "down", "j":
		maxIndex := 0
		switch m.currentView {
		case AccessLogsView:
			maxIndex = len(m.accessLogs) - 1
		case ErrorLogsView:
			maxIndex = len(m.errorLogs) - 1
		}
		if m.selectedIndex < maxIndex {
			m.selectedIndex++
		}
		return m, nil

	case "home", "g":
		m.selectedIndex = 0
		return m, nil

	case "end", "G":
		switch m.currentView {
		case AccessLogsView:
			m.selectedIndex = len(m.accessLogs) - 1
		case ErrorLogsView:
			m.selectedIndex = len(m.errorLogs) - 1
		}
		return m, nil

	case "d":
		// Toggle demo mode. When switching ON, populate immediately from the
		// demo data generator so the view is never blank. When switching OFF,
		// fire a real fetch so the UI reflects live data without waiting for
		// the next tick.
		m.cfg.DemoMode = !m.cfg.DemoMode
		m.gen++
		if m.cfg.DemoMode {
			m.accessLogs = logs.GenerateDemoLogs(demoRecords)
			m.metrics = logs.CalculateMetrics(m.accessLogs)
			m.err = nil
			m.loading = false
			return m, nil
		}
		if m.rejected || m.polling {
			return m, nil
		}
		m.loading = true
		m.polling = true
		return m, m.fetchData()
	}

	return m, nil
}

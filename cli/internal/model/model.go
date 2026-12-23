package model

import (
	"context"
	"errors"
	"net/http"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

// ViewMode represents the current view
type ViewMode int

const (
	DashboardView ViewMode = iota
	AccessLogsView
	ErrorLogsView
)

// Model represents the application state
type Model struct {
	cfg         *config.Config
	currentView ViewMode
	width       int
	height      int

	// Data
	accessLogs  []logs.TraefikLog
	errorLogs   []logs.TraefikLog
	metrics     *logs.Metrics
	systemStats *logs.SystemStats

	// State
	loading       bool
	err           error
	lastUpdate    time.Time
	selectedIndex int

	// Navigation
	activeTab int

	// Flags
	quitting bool

	// Agent connection. ctx is cancelled on quit, which ends any request
	// in flight.
	agent  *agentclient.Client
	ctx    context.Context
	cancel context.CancelFunc
	// polling is true while a fetch is in flight; no other one starts.
	polling bool
	// rejected is true once the agent has refused the token; polling
	// stops for good.
	rejected bool
	// handshakePending is true when the version handshake could not reach
	// the agent before start; the next fetch runs it first.
	handshakePending bool
	// systemDenied is true once the token was refused the system scope.
	systemDenied bool
	// fatal is set when the agent turns out to be incompatible after
	// start; the program then quits and main exits 2.
	fatal error
}

// AgentOptions turns the configuration into agent client options.
func AgentOptions(cfg *config.Config) agentclient.Options {
	return agentclient.Options{
		BaseURL:        cfg.AgentURL,
		Token:          cfg.AuthToken,
		ProxyUser:      cfg.ProxyUser,
		ProxyPassword:  cfg.ProxyPassword,
		RequestTimeout: cfg.RequestTimeout,
	}
}

// NewModel creates a new Model with its own agent client.
func NewModel(cfg *config.Config) Model {
	agent, err := agentclient.New(AgentOptions(cfg))
	m := New(cfg, agent)
	if err != nil {
		m.err = err
	}
	return m
}

// New creates a model that polls through agent.
func New(cfg *config.Config, agent *agentclient.Client) Model {
	ctx, cancel := context.WithCancel(context.Background())
	return Model{
		cfg:         cfg,
		currentView: DashboardView,
		loading:     true,
		lastUpdate:  time.Now(),
		activeTab:   0,
		agent:       agent,
		ctx:         ctx,
		cancel:      cancel,
		polling:     true, // Init starts the first fetch
	}
}

// WithPendingHandshake starts the model in an error state after the
// handshake could not reach the agent; the next fetch runs it again.
func (m Model) WithPendingHandshake(err error) Model {
	m.handshakePending = true
	m.err = err
	return m
}

// Fatal returns the reason the program quit on its own, if any.
func (m Model) Fatal() error { return m.fatal }

// Init initializes the model
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.fetchData(),
		m.tick(),
	)
}

// tick returns a command that waits for the refresh interval
func (m Model) tick() tea.Cmd {
	return tea.Tick(m.cfg.RefreshInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// fetchData fetches all data from the agent. Each request is bounded by the
// client's timeout and by the model's root context, cancelled on quit.
func (m Model) fetchData() tea.Cmd {
	agent, ctx, cfg := m.agent, m.ctx, m.cfg
	handshake, system := m.handshakePending, m.cfg.SystemMonitoring && !m.systemDenied
	startErr := m.err
	return func() tea.Msg {
		if agent == nil {
			return errMsg{startErr}
		}
		if handshake {
			if _, err := agent.Handshake(ctx, buildinfo.Version); err != nil {
				var ie *agentclient.IncompatibleError
				if errors.As(err, &ie) {
					return incompatibleMsg{err}
				}
				return errMsg{err}
			}
		}

		// Fetch access logs
		accessLogs, err := logs.FetchAccessLogs(ctx, agent, cfg.MaxLogs)
		if err != nil {
			return errMsg{err}
		}

		// Fetch error logs
		errorLogs, err := logs.FetchErrorLogs(ctx, agent, 100)
		if err != nil {
			return errMsg{err}
		}

		// Calculate metrics
		metrics := logs.CalculateMetrics(accessLogs)

		// Fetch system stats if enabled. A token without the system scope
		// gets 403; the card is then left out and not asked for again.
		var systemStats *logs.SystemStats
		var systemDenied bool
		if system {
			systemStats, err = logs.FetchSystemStats(ctx, agent)
			var se *agentclient.StatusError
			systemDenied = errors.As(err, &se) && se.Code == http.StatusForbidden
		}

		return dataMsg{
			accessLogs:    accessLogs,
			errorLogs:     errorLogs,
			metrics:       metrics,
			systemStats:   systemStats,
			handshakeDone: handshake,
			systemDenied:  systemDenied,
		}
	}
}

package routes

import (
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

// Handler manages HTTP routes and dependencies
type Handler struct {
	config        *config.Config
	state         *state.StateManager
	migration     Migration
	streamClients atomic.Int32
}

// Migration is what the status payload says about v3 data found at start.
type Migration struct {
	LegacyDetected bool
	Notice         string
}

// SetMigration records the migration notice for the status payload. Call
// it before serving.
func (h *Handler) SetMigration(m Migration) { h.migration = m }

// NewHandler creates a new Handler with the given configuration
func NewHandler(cfg *config.Config, sm *state.StateManager) *Handler {
	return &Handler{
		config: cfg,
		state:  sm,
	}
}

package routes

import (
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
)

// Handler manages HTTP routes and dependencies
type Handler struct {
	config        *config.Config
	state         *state.StateManager
	migration     Migration
	streamClients atomic.Int32

	// baseCtx ends when the agent stops; open v1 streams then send
	// end{server_shutdown}.
	baseCtx context.Context
	// signer issues and checks v1 stream cursors.
	signerOnce sync.Once
	signer     cursorSigner
	// heartbeat is the v1 stream's comment interval; zero means 15s.
	heartbeat time.Duration

	readersMu sync.Mutex
	readers   map[string]bool // durable readers with an open stream
}

// Migration is what the status payload says about v3 data found at start.
type Migration struct {
	LegacyDetected bool
	Notice         string
}

// SetMigration records the migration notice for the status payload. Call
// it before serving.
func (h *Handler) SetMigration(m Migration) { h.migration = m }

// SetBaseContext gives the handler the agent's base context, which ends
// when the agent stops. Call it before serving.
func (h *Handler) SetBaseContext(ctx context.Context) { h.baseCtx = ctx }

// SetStreamIdentity sets the agent ID and the key that v1 stream cursors
// are bound to. Call it before serving; without it a random key and the ID
// "agent" are used, so cursors do not survive a restart.
func (h *Handler) SetStreamIdentity(agentID string, key []byte) {
	h.signerOnce.Do(func() { h.signer = cursorSigner{agentID: agentID, key: key} })
}

func (h *Handler) streamSigner() cursorSigner {
	h.signerOnce.Do(func() {
		key := make([]byte, cursorKeyLen)
		_, _ = rand.Read(key)
		h.signer = cursorSigner{agentID: "agent", key: key}
	})
	return h.signer
}

// lockReader marks a durable reader as streaming; false when it already is.
func (h *Handler) lockReader(name string) bool {
	h.readersMu.Lock()
	defer h.readersMu.Unlock()
	if h.readers == nil {
		h.readers = map[string]bool{}
	}
	if h.readers[name] {
		return false
	}
	h.readers[name] = true
	return true
}

func (h *Handler) unlockReader(name string) {
	h.readersMu.Lock()
	delete(h.readers, name)
	h.readersMu.Unlock()
}

// NewHandler creates a new Handler with the given configuration
func NewHandler(cfg *config.Config, sm *state.StateManager) *Handler {
	return &Handler{
		config: cfg,
		state:  sm,
	}
}

// Package state holds the agent's read progress.
//
// Durable progress belongs to named readers, such as the dashboard's ingest,
// and lives in Checkpoints: one entry per reader and per log source, written
// to the agent's own v4 state directory by a single writer goroutine.
//
// Ad-hoc HTTP reads keep the cursor their client sends back. The shared
// per-path cursor that GetFilePosition and SetFilePosition still offer to the
// log handlers is kept in memory only and is never written to disk; the
// handlers move to client-held cursors in T10.5.
package state

import (
	"context"
	"errors"
	"sync"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

// StateManager owns the agent's checkpoints and the in-memory HTTP cursor.
type StateManager struct {
	config        *config.Config
	checkpoints   *Checkpoints
	positions     map[string]int64
	positionMutex sync.RWMutex
}

// NewStateManager returns a manager without durable checkpoints. Tests and
// callers that only need the HTTP cursor use it; the agent uses Open.
func NewStateManager(cfg *config.Config) *StateManager {
	return &StateManager{config: cfg, positions: make(map[string]int64)}
}

// Open returns a manager whose checkpoints live in cfg.StateDir. It fails
// when the state directory cannot hold them, for example when another agent
// process holds the lock. A corrupt checkpoint file does not fail Open: it
// is left as it is and the status reports it.
func Open(cfg *config.Config) (*StateManager, error) {
	if cfg.StateDir == "" {
		return nil, errors.New("state: the v4 state directory is not set")
	}
	cp, err := OpenCheckpoints(CheckpointOptions{Dir: cfg.StateDir, FlushInterval: cfg.CheckpointFlushInterval})
	if err != nil {
		return nil, err
	}
	sm := NewStateManager(cfg)
	sm.checkpoints = cp
	return sm, nil
}

// Checkpoints returns the durable checkpoints, or nil when the manager was
// made without them.
func (sm *StateManager) Checkpoints() *Checkpoints { return sm.checkpoints }

// CheckpointStatus reports the checkpoints' state for the status payload,
// or nil when the manager has none.
func (sm *StateManager) CheckpointStatus() *CheckpointStatus {
	if sm == nil || sm.checkpoints == nil {
		return nil
	}
	s := sm.checkpoints.Status()
	return &s
}

// Flush writes pending checkpoints and waits until they are durable.
func (sm *StateManager) Flush(ctx context.Context) error {
	if sm.checkpoints == nil {
		return nil
	}
	return sm.checkpoints.Flush(ctx)
}

// Close flushes the checkpoints, stops their writer and releases the lock.
func (sm *StateManager) Close(ctx context.Context) error {
	if sm.checkpoints == nil {
		return nil
	}
	return sm.checkpoints.Close(ctx)
}

// GetFilePosition returns the in-memory HTTP cursor for a path, or -1 when
// there is none (the handlers then tail the file).
func (sm *StateManager) GetFilePosition(path string) int64 {
	sm.positionMutex.RLock()
	defer sm.positionMutex.RUnlock()
	if pos, exists := sm.positions[path]; exists {
		return pos
	}
	return -1
}

// SetFilePosition updates the in-memory HTTP cursor for a path. It is never
// written to disk: ad-hoc reads do not write checkpoints.
func (sm *StateManager) SetFilePosition(path string, position int64) {
	sm.positionMutex.Lock()
	sm.positions[path] = position
	sm.positionMutex.Unlock()
}

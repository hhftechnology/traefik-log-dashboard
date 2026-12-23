package state

import (
	"context"
	"os"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

// The v3-era tests of SavePositions and LoadPositions were replaced when the
// shared position file gave way to per-reader checkpoints:
//   - TestSaveAndLoadPositions        -> TestCheckpointSurvivesRestart
//   - TestSavePositions_AtomicWrite   -> TestCheckpointAtomicReplace
//   - TestSetFilePosition_AsyncSave   -> TestCheckpointWritesSerialized and
//     TestSetFilePositionStaysInMemory (ad-hoc reads no longer write)
//   - TestSavePositions_EmptyPositionFile and
//     TestNewStateManager_NonExistentFile -> TestNewStateManagerHasNoCheckpoints
//     and TestOpenStartsEmpty

func TestNewStateManagerHasNoCheckpoints(t *testing.T) {
	sm := NewStateManager(&config.Config{})
	if sm.Checkpoints() != nil || sm.CheckpointStatus() != nil {
		t.Fatal("a manager made without Open must not have checkpoints")
	}
	if err := sm.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := sm.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if pos := sm.GetFilePosition("/some/log"); pos != -1 {
		t.Errorf("GetFilePosition on empty manager = %d, want -1", pos)
	}
}

func TestGetSetFilePosition(t *testing.T) {
	sm := NewStateManager(&config.Config{})
	const path = "/var/log/traefik/access.log"
	sm.SetFilePosition(path, 4096)
	if got := sm.GetFilePosition(path); got != 4096 {
		t.Errorf("GetFilePosition(%q) = %d, want 4096", path, got)
	}
	if got := sm.GetFilePosition("/no/such/file"); got != -1 {
		t.Errorf("GetFilePosition on unknown path = %d, want -1", got)
	}
}

// TestSetFilePositionStaysInMemory checks that the ad-hoc HTTP cursor is
// never written to disk, so only named readers have durable progress.
func TestSetFilePositionStaysInMemory(t *testing.T) {
	dir := t.TempDir()
	sm, err := Open(&config.Config{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	sm.SetFilePosition("/var/log/traefik/access.log", 65536)
	if err := sm.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sm.Checkpoints().Path()); !os.IsNotExist(err) {
		t.Fatalf("an ad-hoc cursor created the checkpoint file: %v", err)
	}
}

func TestOpenStartsEmpty(t *testing.T) {
	sm, err := Open(&config.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sm.Close(context.Background()) //nolint:errcheck // test cleanup
	s := sm.CheckpointStatus()
	if s == nil || s.State != CheckpointStateOK || s.Checkpoints != 0 || s.Pending {
		t.Fatalf("status %+v, want an empty healthy store", s)
	}
}

func TestOpenRequiresStateDir(t *testing.T) {
	if _, err := Open(&config.Config{}); err == nil {
		t.Fatal("Open without a state directory must fail")
	}
}

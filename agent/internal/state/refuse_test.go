package state

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

func TestForget(t *testing.T) {
	dir := t.TempDir()
	c := openStore(t, CheckpointOptions{Dir: dir})
	if err := c.Commit("a", srcAccess, 10, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.Forget("a", srcAccess); err != nil {
		t.Fatal(err)
	}
	if err := c.Forget("a", srcAccess); err != nil {
		t.Errorf("forgetting twice: %v", err)
	}
	flush(t, c)
	if _, ok := offsetIn(readCheckpointFile(t, c.Path()), "a", srcAccess); ok {
		t.Error("the checkpoint is still in the file")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Forget("a", srcAccess); !errors.Is(err, ErrCheckpointsClosed) {
		t.Errorf("after close: %v", err)
	}
	if err := c.Flush(ctx); err == nil {
		t.Error("flush after close gave no error")
	}
}

func TestOpenRefusesBadDirectory(t *testing.T) {
	if _, err := OpenCheckpoints(CheckpointOptions{}); err == nil {
		t.Error("no directory gave no error")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(&config.Config{StateDir: filepath.Join(file, "x")}); err == nil {
		t.Error("a directory under a file gave no error")
	}
}

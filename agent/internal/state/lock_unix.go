//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package state

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// lockCheckpoints takes an exclusive flock on path for the life of the
// process, so two agents never write one checkpoint file. The lock file is
// left in place; only the lock is released.
func lockCheckpoints(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, checkpointFileMode) //nolint:gosec // path is inside the checked v4 state directory
	if err != nil {
		return nil, fmt.Errorf("checkpoints: open lock: %w", err)
	}
	fd := int(f.Fd()) //nolint:gosec // a file descriptor always fits in int
	for {
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrCheckpointLocked
		}
		return nil, fmt.Errorf("checkpoints: lock: %w", err)
	}
	return func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// syncDir makes a rename in dir durable.
func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // dir is the checked v4 state directory
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}

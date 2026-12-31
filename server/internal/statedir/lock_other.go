//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package statedir

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"
)

// lock creates path exclusively, polling until ctx ends, and removes it on
// release. Systems without flock use this; a crash can leave the file
// behind, and it must then be removed by hand.
func lock(ctx context.Context, path string) (func(), error) {
	for {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return func() {
				_ = f.Close()
				_ = os.Remove(path)
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ErrLockTimeout
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// syncDir is a no-op where directories cannot be synced.
func syncDir(string) error { return nil }

// holdShared creates path exclusively, so only one dashboard runs on the
// directory, and removes it on release. A crash can leave it behind; it
// must then be removed by hand.
func holdShared(ctx context.Context, path string) (func(), error) { return lock(ctx, path) }

// tryExclusive creates path exclusively without waiting, and returns
// ErrInUse when it exists.
func tryExclusive(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, ErrInUse
	}
	if err != nil {
		return nil, err
	}
	return func() {
		_ = f.Close()
		_ = os.Remove(path)
	}, nil
}

// tryEngine takes no lock here: without flock, a lock file left by a
// crashed dashboard would stop every later start, so only flock platforms
// enforce one dashboard per SQLite state directory.
func tryEngine(string) (func(), error) { return func() {}, nil }

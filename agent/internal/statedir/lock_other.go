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

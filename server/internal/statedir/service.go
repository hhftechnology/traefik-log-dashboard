package statedir

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"
)

// ServiceLockName is the file a running dashboard holds a shared lock on
// for as long as it runs. Restore takes it exclusively, so it refuses to
// replace state while a dashboard uses the directory, and a dashboard that
// starts during a restore waits for it to finish.
const ServiceLockName = "service.lock"

// ErrInUse means a running dashboard holds the state directory.
var ErrInUse = errors.New("a running dashboard is using this state directory")

// ErrNotInitialized means the state directory has no marker yet.
var ErrNotInitialized = errors.New("the v4 state directory is not initialized; start the dashboard once first")

// HoldService takes the shared service lock on the opened state directory
// and keeps it until release is called. It waits up to timeout (zero means
// 10 seconds) for a restore that holds the lock to finish.
func HoldService(ctx context.Context, st *State, timeout time.Duration) (release func(), err error) {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	release, err = holdShared(lctx, filepath.Join(st.Dir, ServiceLockName))
	if err != nil {
		return nil, &InitError{Op: "service lock", Err: err}
	}
	return release, nil
}

// EngineLockName is the lock a dashboard holds on its state directory
// while it runs on SQLite.
const EngineLockName = "engine.lock"

// ErrEngineInUse means another dashboard runs on SQLite in this state
// directory. Its text is safe to show in readiness.
var ErrEngineInUse = errors.New("another dashboard is running on this state directory; " +
	"SQLite allows one dashboard per state directory: stop the other one, or use PostgreSQL to run more than one")

// HoldEngine takes the SQLite engine lock exclusively without waiting and
// keeps it until release is called, so a second dashboard on the same
// state, such as a second container on one volume, refuses to open the
// database instead of running beside the first. It returns
// ErrEngineInUse while another dashboard holds it. Backup and restore do
// not take it: backup runs beside the dashboard, and restore has its own
// exclusive service lock.
func HoldEngine(st *State) (release func(), err error) {
	release, err = tryEngine(filepath.Join(st.Dir, EngineLockName))
	if errors.Is(err, ErrInUse) {
		return nil, ErrEngineInUse
	}
	if err != nil {
		return nil, &InitError{Op: "engine lock", Err: err}
	}
	return release, nil
}

// LockExclusive takes the service lock exclusively without waiting. It
// returns ErrInUse while a dashboard runs on the directory.
func LockExclusive(st *State) (release func(), err error) {
	return tryExclusive(filepath.Join(st.Dir, ServiceLockName))
}

// Inspect checks the paths like Open and reads the existing marker, but
// creates and changes nothing. It returns ErrNotInitialized when the
// directory or its marker does not exist yet. Backup and restore use it.
func Inspect(o Options) (*State, error) {
	dir, err := checkPaths(o)
	if err != nil {
		return nil, err
	}
	if err := checkSameFiles(dir, o); err != nil {
		return nil, err
	}
	m, err := readMarker(filepath.Join(dir, MarkerName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotInitialized
	}
	if err != nil {
		return nil, fmt.Errorf("read marker: %w", err)
	}
	return &State{Dir: dir, Marker: m}, nil
}

// WithinLegacy reports whether path is the v3 data directory's own file
// area: inside the v3 data directory but outside every v4 directory
// (<data>/v4). Backups are never written there.
func WithinLegacy(legacyRoot, path string) (bool, error) {
	if legacyRoot == "" {
		return false, nil
	}
	root, err := resolve(legacyRoot)
	if err != nil {
		return false, nil //nolint:nilerr // a v3 directory that does not exist holds nothing
	}
	p, err := resolve(path)
	if err != nil {
		return false, err
	}
	if p != root && !within(p, root) {
		return false, nil
	}
	v4 := filepath.Join(root, "v4")
	return p != v4 && !within(p, v4), nil
}

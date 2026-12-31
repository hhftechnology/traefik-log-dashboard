//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package state

// lockCheckpoints is a no-op where flock is missing. A lock file that a
// crash leaves behind would stop every later start, which is worse than the
// unlikely case of two agents sharing one state directory there.
func lockCheckpoints(string) (func(), error) { return func() {}, nil }

// syncDir is a no-op where directories cannot be synced.
func syncDir(string) error { return nil }

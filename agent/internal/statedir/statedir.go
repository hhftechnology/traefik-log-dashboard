// Package statedir prepares the agent's own v4 state directory.
//
// v4 never shares storage with v3. On start, Open checks that the v4 state
// directory cannot reach a v3 file, looks for v3 data with os.Lstat only,
// creates the directory if needed and writes a state.json marker once. Every
// later start reuses that marker as it is. Nothing here opens, writes,
// renames or changes the mode of a v3 file.
package statedir

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/config"
)

const (
	// Service is the name written into the marker.
	Service = "agent"
	// MarkerName is the marker file inside the state directory.
	MarkerName = "state.json"
	// FormatVersion is the marker format this build writes and reads.
	FormatVersion = 1
	// SettingStateDir is the variable that sets the state directory.
	SettingStateDir = "TRAEFIK_LOG_DASHBOARD_STATE_DIR"

	lockName       = "state.lock"
	defaultTimeout = 10 * time.Second
	dirMode        = 0o700
	parentMode     = 0o755
	markerMode     = 0o600
)

// NoticeText is the migration notice shown when v3 data is present.
const NoticeText = "A v3 position file was found and left untouched. The v4 agent keeps its own read positions " +
	"and started without one; it never reads or writes the v3 file. " +
	"See the README section on upgrading from v3 to set v4 up or to keep running a pinned v3 release."

// Marker is the content of state.json.
type Marker struct {
	FormatVersion    int        `json:"format_version"`
	Service          string     `json:"service"`
	InstallID        string     `json:"install_id"`
	CreatedAt        time.Time  `json:"created_at"`
	LegacyDetected   bool       `json:"legacy_detected"`
	LegacyDetectedAt *time.Time `json:"legacy_detected_at,omitempty"`
}

// Options says where the state directory goes and what it must stay away
// from. Build it with ForConfig unless a test needs something else.
type Options struct {
	// Dir is the v4 state directory.
	Dir string
	// LegacyRoot is the directory of the v3 position file. Dir may sit
	// inside it but may not be it or hold it.
	LegacyRoot string
	// LegacyFiles are the v3 files: the position file and its temp file.
	LegacyFiles []string
	// Reserved lists paths Dir may not equal, hold or sit inside, such as
	// the dashboard's v4 directory and the Traefik log paths.
	Reserved []string
	// Timeout bounds the wait for another start holding the init lock.
	// Zero means 10 seconds.
	Timeout time.Duration
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
}

// ForConfig returns the options for the configured agent: the state dir
// must not reach the v3 position file, its directory, the dashboard's
// default v4 directory or the Traefik logs.
func ForConfig(cfg *config.Config) Options {
	root := filepath.Dir(cfg.LegacyPositionFile)
	return Options{
		Dir:         cfg.StateDir,
		LegacyRoot:  root,
		LegacyFiles: []string{cfg.LegacyPositionFile, cfg.LegacyPositionFile + ".tmp"},
		Reserved:    []string{filepath.Join(root, "v4", "dashboard"), cfg.AccessPath, cfg.ErrorPath},
	}
}

// State is an initialized v4 state directory.
type State struct {
	// Dir is the resolved absolute path of the state directory.
	Dir string
	// Marker is the marker as stored.
	Marker Marker
	// Created is true when this start wrote the marker.
	Created bool
	// LegacyFound lists the v3 files seen on this start.
	LegacyFound []string
	now         time.Time
}

// LegacyDetected reports whether v3 data was found, either when the state
// was created or on this start.
func (s *State) LegacyDetected() bool {
	return s.Marker.LegacyDetected || len(s.LegacyFound) > 0
}

// LegacyDetectedAt is when v3 data was first seen, or nil when it never was.
func (s *State) LegacyDetectedAt() *time.Time {
	if s.Marker.LegacyDetectedAt != nil {
		t := *s.Marker.LegacyDetectedAt
		return &t
	}
	if len(s.LegacyFound) > 0 {
		t := s.now
		return &t
	}
	return nil
}

// ConfigError means the configured paths are unsafe. Fix the settings; the
// process should not start.
type ConfigError struct {
	Setting string
	Path    string
	Reason  string
}

func (e *ConfigError) Error() string {
	return fmt.Sprintf("%s=%q: %s", e.Setting, e.Path, e.Reason)
}

// InitError means the state directory could not be prepared: it is not
// writable, the disk is full, the marker is unreadable or another start
// held the lock too long. Readiness fails; no file is changed or removed.
type InitError struct {
	Op  string
	Err error
}

func (e *InitError) Error() string { return "v4 state: " + e.Op + ": " + e.Err.Error() }
func (e *InitError) Unwrap() error { return e.Err }

// ErrCorruptMarker is wrapped by InitError when state.json exists but is not
// a valid marker for this service. It is never replaced automatically.
var ErrCorruptMarker = errors.New("state.json is not a valid marker and was left as it is")

// ErrLockTimeout is wrapped by InitError when another start held the init
// lock for longer than the timeout.
var ErrLockTimeout = errors.New("another start is initializing the same directory")

// Open checks the paths, detects v3 data and creates or reuses the marker.
// The init lock is held only while Open runs, so two starts on one
// directory take turns and exactly one of them writes the marker.
func Open(ctx context.Context, o Options) (*State, error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	dir, err := checkPaths(o)
	if err != nil {
		return nil, err
	}
	legacy := detectLegacy(o.LegacyFiles)

	if err := checkSameFiles(dir, o); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(dir), parentMode); err != nil {
		return nil, &InitError{Op: "create parent directory", Err: err}
	}
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, &InitError{Op: "create directory", Err: err}
	}
	if fi, err := os.Lstat(dir); err != nil {
		return nil, &InitError{Op: "check directory", Err: err}
	} else if !fi.IsDir() {
		return nil, &InitError{Op: "check directory", Err: errors.New("the path exists and is not a directory")}
	}
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock, err := lock(lctx, filepath.Join(dir, lockName))
	if err != nil {
		return nil, &InitError{Op: "lock", Err: err}
	}
	defer unlock()

	st := &State{Dir: dir, LegacyFound: legacy, now: now().UTC()}
	m, err := readMarker(filepath.Join(dir, MarkerName))
	switch {
	case err == nil:
		st.Marker = m
		return st, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, &InitError{Op: "read marker", Err: err}
	}

	m, err = newMarker(st.now, len(legacy) > 0)
	if err != nil {
		return nil, &InitError{Op: "create install ID", Err: err}
	}
	if err := writeMarker(dir, m); err != nil {
		return nil, &InitError{Op: "write marker", Err: err}
	}
	st.Marker = m
	st.Created = true
	return st, nil
}

func newMarker(now time.Time, legacy bool) (Marker, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Marker{}, err
	}
	m := Marker{
		FormatVersion:  FormatVersion,
		Service:        Service,
		InstallID:      hex.EncodeToString(b[:]),
		CreatedAt:      now,
		LegacyDetected: legacy,
	}
	if legacy {
		t := now
		m.LegacyDetectedAt = &t
	}
	return m, nil
}

func readMarker(path string) (Marker, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Marker{}, err
	}
	var m Marker
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&m); err != nil {
		return Marker{}, fmt.Errorf("%w: %v", ErrCorruptMarker, err)
	}
	switch {
	case m.FormatVersion < 1:
		return Marker{}, fmt.Errorf("%w: format_version missing", ErrCorruptMarker)
	case m.FormatVersion > FormatVersion:
		return Marker{}, fmt.Errorf("%w: format_version %d is newer than this release reads (%d)", ErrCorruptMarker, m.FormatVersion, FormatVersion)
	case m.Service != Service:
		return Marker{}, fmt.Errorf("%w: it belongs to service %q", ErrCorruptMarker, m.Service)
	case len(m.InstallID) != 32:
		return Marker{}, fmt.Errorf("%w: install_id missing or malformed", ErrCorruptMarker)
	case m.CreatedAt.IsZero():
		return Marker{}, fmt.Errorf("%w: created_at missing", ErrCorruptMarker)
	}
	return m, nil
}

// writeMarker writes a temp file, syncs it, renames it into place and syncs
// the directory, so a crash leaves either no marker or a whole one.
func writeMarker(dir string, m Marker) (err error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	f, err := os.CreateTemp(dir, MarkerName+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(markerMode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(dir, MarkerName)); err != nil {
		return err
	}
	return syncDir(dir)
}

// PublicMessage describes err without host paths, for the readiness report,
// which callers may see.
func PublicMessage(err error) string {
	var ie *InitError
	if !errors.As(err, &ie) {
		return "v4 state is not ready"
	}
	cause := ie.Err
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.Is(cause, ErrCorruptMarker):
		cause = ErrCorruptMarker
	case errors.As(cause, &pe):
		cause = pe.Err
	case errors.As(cause, &le):
		cause = le.Err
	}
	return "v4 state: " + ie.Op + ": " + cause.Error()
}

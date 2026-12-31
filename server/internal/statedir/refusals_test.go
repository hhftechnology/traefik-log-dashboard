package statedir

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenRefusesUnusablePaths checks that a state directory that can't
// be used is named in the error, with the reason, and is left alone.
func TestOpenRefusesUnusablePaths(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(dir, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	var ce *ConfigError
	for name, o := range map[string]Options{
		"empty":             {Dir: " "},
		"link loop":         {Dir: loop},
		"link loop as v3":   {Dir: other, LegacyRoot: loop},
		"is the v3 data":    {Dir: dir, LegacyRoot: dir},
		"another service's": {Dir: other, Reserved: []string{" ", loop, other}},
	} {
		if _, err := Open(ctx, o); !errors.As(err, &ce) || ce.Setting != SettingStateDir || !strings.HasPrefix(err.Error(), SettingStateDir+"=") {
			t.Errorf("%s = %v", name, err)
		}
	}
	var ie *InitError
	for name, o := range map[string]Options{
		"a file":       {Dir: file},
		"under a file": {Dir: filepath.Join(file, "state")},
	} {
		_, err := Open(ctx, o)
		if !errors.As(err, &ie) {
			t.Errorf("%s = %v", name, err)
			continue
		}
		if msg := PublicMessage(err); strings.Contains(msg, dir) || !strings.HasPrefix(msg, "v4 state: ") {
			t.Errorf("%s: public message = %q", name, msg)
		}
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "kept" {
		t.Errorf("the file in the way = %q, %v", b, err)
	}
	if got := PublicMessage(errors.New("inside " + dir)); got != "v4 state is not ready" {
		t.Errorf("message for another error = %q", got)
	}
}

// TestMarkerProblems checks each way state.json can be wrong. None of
// them makes a new installation.
func TestMarkerProblems(t *testing.T) {
	const id = "00112233445566778899aabbccddeeff"
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, MarkerName)
	for name, raw := range map[string]string{
		"no version":    `{}`,
		"other service": `{"format_version":1,"service":"synthetic"}`,
		"short ID":      `{"format_version":1,"service":"` + Service + `","install_id":"1"}`,
		"no time":       `{"format_version":1,"service":"` + Service + `","install_id":"` + id + `"}`,
	} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(context.Background(), Options{Dir: dir}); !errors.Is(err, ErrCorruptMarker) {
			t.Errorf("%s = %v", name, err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != raw {
			t.Errorf("%s: the marker became %q, %v", name, b, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), Options{Dir: dir}); err == nil {
		t.Error("a directory was read as the marker")
	}
	gone := filepath.Join(dir, "missing")
	if err := writeMarker(gone, Marker{}); err == nil {
		t.Error("a marker was written to a missing directory")
	}
	if err := syncDir(gone); err == nil {
		t.Error("a missing directory was synced")
	}
	for name, take := range map[string]func() (func(), error){
		"lock":   func() (func(), error) { return lock(context.Background(), filepath.Join(gone, "l")) },
		"shared": func() (func(), error) { return holdShared(context.Background(), filepath.Join(gone, "l")) },
		"engine": func() (func(), error) { return tryEngine(filepath.Join(gone, "l")) },
	} {
		if _, err := take(); err == nil {
			t.Errorf("%s: a lock was taken in a missing directory", name)
		}
	}
}

func TestSharedLockWaits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l")
	release, err := tryExclusive(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tryExclusive(path); !errors.Is(err, ErrInUse) {
		t.Errorf("second exclusive lock = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := holdShared(ctx, path); !errors.Is(err, ErrLockTimeout) {
		t.Errorf("shared lock beside an exclusive one = %v", err)
	}
	release()
	free, err := holdShared(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	free()
}

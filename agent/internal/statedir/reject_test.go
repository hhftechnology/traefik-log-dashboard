package statedir

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRefusesUnsafePaths(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(base, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		o    Options
		want string
		conf bool
	}{
		{"empty", Options{Dir: " "}, "is empty", true},
		{"link to itself", Options{Dir: loop}, "too many links", true},
		{"holds the v3 directory", Options{Dir: base, LegacyRoot: filepath.Join(base, "v3")}, "is or holds", true},
		{"v3 directory is a broken link", Options{Dir: filepath.Join(base, "s"), LegacyRoot: loop}, "cannot resolve the v3", true},
		{"is a v3 file", Options{Dir: filepath.Join(base, "pos"), LegacyFiles: []string{" ", loop, filepath.Join(base, "pos")}}, "reaches the v3 file", true},
		{"overlaps a log path", Options{Dir: filepath.Join(base, "logs", "x"), Reserved: []string{"", loop, filepath.Join(base, "logs")}}, "overlaps", true},
		{"is a file", Options{Dir: file}, "not a directory", false},
		{"under a file", Options{Dir: filepath.Join(file, "a", "b")}, "create parent directory", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Open(context.Background(), tc.o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
			var ce *ConfigError
			if errors.As(err, &ce) != tc.conf {
				t.Errorf("%T: a settings error is %v, want %v", err, !tc.conf, tc.conf)
			}
			if msg := PublicMessage(err); msg == "" || strings.Contains(msg, base) {
				t.Errorf("the public message %q is empty or shows a path", msg)
			}
		})
	}
	if msg := PublicMessage(errors.New("open " + base)); msg != "v4 state is not ready" {
		t.Errorf("an unknown error is shown as %q", msg)
	}
}

func TestIncompleteMarkerIsLeftAlone(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for name, tc := range map[string]struct{ marker, want string }{
		"no version": {`{"service":"agent"}`, "format_version missing"},
		"bad id":     {`{"format_version":1,"service":"agent","install_id":"x"}`, "install_id missing or malformed"},
		"no date":    {`{"format_version":1,"service":"agent","install_id":"` + id + `"}`, "created_at missing"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, MarkerName)
			if err := os.WriteFile(path, []byte(tc.marker), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Open(context.Background(), Options{Dir: dir})
			if !errors.Is(err, ErrCorruptMarker) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a corrupt marker: %s", err, tc.want)
			}
			if got := string(readMarkerFile(t, dir)); got != tc.marker {
				t.Errorf("the marker was changed to %q", got)
			}
		})
	}
}

// v3 data that turns up after the state was made is reported from then on.
func TestLegacyFoundLater(t *testing.T) {
	base := t.TempDir()
	o := Options{Dir: filepath.Join(base, "v4", "agent"), LegacyRoot: base, LegacyFiles: []string{filepath.Join(base, ".position")}, Now: clock}
	st, err := Open(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if st.LegacyDetected() || st.LegacyDetectedAt() != nil {
		t.Fatalf("v3 data reported before there is any: %+v", st)
	}
	if err := os.WriteFile(o.LegacyFiles[0], []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = Open(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if at := st.LegacyDetectedAt(); !st.LegacyDetected() || at == nil || !at.Equal(fixedNow) {
		t.Errorf("v3 data reported at %v, want %v", at, fixedNow)
	}
}

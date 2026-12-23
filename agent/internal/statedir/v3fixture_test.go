package statedir

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// v3Time is the modification time given to every synthetic v3 file, so a
// touch by the code under test shows up in the manifest.
var v3Time = time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)

// writeV3 creates a synthetic v3 file with random bytes, the given mode and
// a fixed modification time. The files only look like v3 data by name;
// none is a real SQLite database, and none is committed.
func writeV3(t *testing.T, path string, size int, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, v3Time, v3Time); err != nil {
		t.Fatal(err)
	}
}

// dashboardV3 fills dir with the files a v3 dashboard leaves in DATA_DIR,
// plus one unrelated file.
func dashboardV3(t *testing.T, dir string) {
	t.Helper()
	writeV3(t, filepath.Join(dir, "dashboard.db"), 8192, 0o644)
	writeV3(t, filepath.Join(dir, "dashboard.db-wal"), 4120, 0o644)
	writeV3(t, filepath.Join(dir, "dashboard.db-shm"), 32768, 0o644)
	writeV3(t, filepath.Join(dir, "notes.txt"), 64, 0o640)
}

// agentV3 writes a v3 agent position file and the temp file its save left.
func agentV3(t *testing.T, positionFile string) {
	t.Helper()
	writeV3(t, positionFile, 96, 0o644)
	writeV3(t, positionFile+".tmp", 96, 0o600)
}

type entry struct {
	size  int64
	mode  fs.FileMode
	mtime time.Time
	hash  string
}

// manifest records size, mode, modification time and SHA-256 of every file
// under roots, leaving out anything inside a v4 directory.
func manifest(t *testing.T, roots ...string) map[string]entry {
	t.Helper()
	m := map[string]entry{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "v4" {
					return filepath.SkipDir
				}
				return nil
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			e := entry{size: fi.Size(), mode: fi.Mode(), mtime: fi.ModTime()}
			if fi.Mode().IsRegular() {
				e.hash = hashFile(p)
			}
			m[p] = e
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func hashFile(p string) string {
	data, err := os.ReadFile(p) //nolint:gosec // test-owned temp file
	if err != nil {
		return "unreadable: " + err.Error()
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// assertUnchanged fails for every file of before that is missing or differs
// in after, and for every new file outside a v4 directory.
func assertUnchanged(t *testing.T, before, after map[string]entry) {
	t.Helper()
	for p, b := range before {
		a, ok := after[p]
		switch {
		case !ok:
			t.Errorf("v3 file %s disappeared", p)
		case a != b:
			t.Errorf("v3 file %s changed:\n before %+v\n after  %+v", p, b, a)
		}
	}
	sep := string(filepath.Separator)
	for p := range after {
		if _, ok := before[p]; !ok && !strings.Contains(p, sep+"v4"+sep) {
			t.Errorf("new file outside v4: %s", p)
		}
	}
}

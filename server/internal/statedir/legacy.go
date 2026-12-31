package statedir

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// legacyNames are the files v3's dashboard kept in DATA_DIR: its SQLite
// database and the side files SQLite writes next to it.
var legacyNames = []string{"dashboard.db", "dashboard.db-wal", "dashboard.db-shm", "dashboard.db-journal"}

// detectLegacy lists the v3 files present in root. It uses os.Lstat only:
// it never opens, reads or follows them.
func detectLegacy(root string) []string {
	var found []string
	for _, name := range legacyNames {
		p := filepath.Join(root, name)
		if _, err := os.Lstat(p); err == nil {
			found = append(found, p)
		}
	}
	return found
}

// checkPaths resolves the state directory and every path it must stay away
// from, and returns the resolved state directory. A conflict is a
// ConfigError naming the setting to change.
func checkPaths(o Options) (string, error) {
	if strings.TrimSpace(o.Dir) == "" {
		return "", &ConfigError{Setting: SettingStateDir, Path: o.Dir, Reason: "is empty"}
	}
	dir, err := resolve(o.Dir)
	if err != nil {
		return "", &ConfigError{Setting: SettingStateDir, Path: o.Dir, Reason: err.Error()}
	}
	fail := func(reason string, args ...any) error {
		return &ConfigError{Setting: SettingStateDir, Path: o.Dir, Reason: fmt.Sprintf(reason, args...)}
	}

	if o.LegacyRoot != "" {
		root, err := resolve(o.LegacyRoot)
		if err != nil {
			return "", fail("cannot resolve the v3 data directory: %v", err)
		}
		// Inside the v3 data directory is fine (the default is
		// <data>/v4/dashboard); being it or holding it is not.
		if dir == root || within(root, dir) {
			return "", fail("is or holds the v3 data directory %s; choose a subdirectory such as %s", root, filepath.Join(root, "v4", Service))
		}
		for _, name := range legacyNames {
			f, err := resolve(filepath.Join(root, name))
			if err != nil {
				continue
			}
			if overlaps(dir, f) {
				return "", fail("reaches the v3 file %s", f)
			}
		}
	}
	for _, r := range o.Reserved {
		if strings.TrimSpace(r) == "" {
			continue
		}
		rr, err := resolve(r)
		if err != nil {
			continue
		}
		if overlaps(dir, rr) {
			return "", fail("overlaps %s, which belongs to another service", rr)
		}
	}
	return dir, nil
}

// checkSameFiles compares device and inode numbers, which catches bind
// mounts and other second names that paths alone do not show. It runs
// before the directory is created: a new, empty directory cannot hold or
// alias anything, so checking what already exists is enough.
func checkSameFiles(dir string, o Options) error {
	fail := func(reason string, args ...any) error {
		return &ConfigError{Setting: SettingStateDir, Path: o.Dir, Reason: fmt.Sprintf(reason, args...)}
	}
	if o.LegacyRoot != "" && sameOrAncestor(dir, o.LegacyRoot) {
		return fail("is another name for the v3 data directory or one of its parents")
	}
	var targets []string
	if o.LegacyRoot != "" {
		for _, name := range legacyNames {
			targets = append(targets, filepath.Join(o.LegacyRoot, name))
		}
	}
	targets = append(targets, o.Reserved...)
	for _, t := range targets {
		if t == "" {
			continue
		}
		if sameOrAncestor(dir, t) || sameOrAncestor(t, dir) {
			return fail("is another name for %s or shares a directory with it", t)
		}
	}
	return nil
}

// resolve makes p absolute and resolves symbolic links in the deepest part
// of it that exists, so a path that does not exist yet still resolves to
// where it would be created.
func resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	cur := abs
	var rest []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			return filepath.Join(append([]string{real}, rest...)...), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// within reports whether child is strictly inside parent.
func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func overlaps(a, b string) bool { return a == b || within(a, b) || within(b, a) }

// sameOrAncestor reports whether x is the same file as y or as one of y's
// parent directories, by device and inode. Paths that do not exist never
// match.
func sameOrAncestor(x, y string) bool {
	xi, err := os.Stat(x)
	if err != nil {
		return false
	}
	p, err := filepath.Abs(y)
	if err != nil {
		return false
	}
	for {
		if yi, err := os.Stat(p); err == nil && os.SameFile(xi, yi) {
			return true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

//go:build linux

package system

import (
	"context"
	"testing"

	"golang.org/x/sys/unix"
)

func statfsTotal(t *testing.T, path string) uint64 {
	t.Helper()
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		t.Skipf("statfs %s: %v", path, err)
	}
	return st.Blocks * uint64(st.Bsize) //nolint:gosec // block size is positive
}

// TestDiskStatsConfiguredPath (#99): a configured path reports its own
// filesystem, not "/".
func TestDiskStatsConfiguredPath(t *testing.T) {
	const logDisk = "/dev/shm"
	want := statfsTotal(t, logDisk)
	root := statfsTotal(t, "/")
	if want == root {
		t.Skip("/dev/shm and / have the same size here; the test can't tell them apart")
	}
	disks := MeasureDisks(context.Background(), []string{logDisk, t.TempDir()})
	if len(disks) != 2 {
		t.Fatalf("disks = %+v", disks)
	}
	d := disks[0]
	if d.Path != logDisk || d.Total == nil || d.Used == nil {
		t.Fatalf("disk = %+v", d)
	}
	if *d.Total != want {
		t.Fatalf("total %d, want %d of %s (/ has %d)", *d.Total, want, logDisk, root)
	}
	if d.MountPoint != logDisk {
		t.Errorf("mount point = %q, want %q", d.MountPoint, logDisk)
	}
	// The v3 resources route measures the configured path too.
	info, err := getDiskStats(logDisk)
	if err != nil || info.Total != want {
		t.Fatalf("resources disk = %+v, %v; want total %d", info, err, want)
	}
}

func TestDiskStatsMissingPathIsNull(t *testing.T) {
	disks := MeasureDisks(context.Background(), []string{"/does/not/exist/here"})
	if len(disks) != 1 || disks[0].Total != nil || disks[0].Used != nil {
		t.Fatalf("missing path: %+v", disks)
	}
}

func TestMountOf(t *testing.T) {
	mounts := []string{"/", "/var", "/var/log", "/var/logs2"}
	for path, want := range map[string]string{
		"/var/log/traefik": "/var/log",
		"/var/logs2/x":     "/var/logs2",
		"/var/lo":          "/var",
		"/etc":             "/",
	} {
		if got := mountOf(path, mounts); got != want {
			t.Errorf("mountOf(%s) = %s, want %s", path, got, want)
		}
	}
}

func TestMeasureReportNeverZeroForUnknown(t *testing.T) {
	r := Measure(context.Background(), []string{"/"})
	if r.CollectedAt.IsZero() || r.Cores == nil || *r.Cores < 1 {
		t.Fatalf("report = %+v", r)
	}
	if r.CPUPercent != nil && (*r.CPUPercent < 0 || *r.CPUPercent > 100) {
		t.Fatalf("cpu = %v", *r.CPUPercent)
	}
}

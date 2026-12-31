package system

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
)

// Report is the agent's v1 system report. Unknown values are nil, never 0.
type Report struct {
	CollectedAt time.Time
	CPUPercent  *float64
	Cores       *int
	MemTotal    *uint64
	MemUsed     *uint64
	Disks       []DiskUsage
}

// DiskUsage is the filesystem of one configured path.
type DiskUsage struct {
	// Path is the path as configured.
	Path string
	// MountPoint is the mount the path is on, "" when it can't be found.
	MountPoint string
	Total      *uint64
	Used       *uint64
}

// cpuSample is how long CPU use is sampled for.
const cpuSample = 500 * time.Millisecond

// Measure reads CPU, memory and the filesystem of each disk path. A value
// that can't be read stays nil; nothing here fails the whole report. ctx
// bounds the CPU sample.
func Measure(ctx context.Context, diskPaths []string) Report {
	r := Report{CollectedAt: time.Now().UTC()}
	if n := runtime.NumCPU(); n > 0 {
		r.Cores = &n
	}
	if p, err := cpu.PercentWithContext(ctx, cpuSample, false); err == nil && len(p) == 1 {
		v := min(max(parseFloat(p[0], 1), 0), 100)
		r.CPUPercent = &v
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil && vm.Total > 0 {
		total, used := vm.Total, vm.Used
		r.MemTotal, r.MemUsed = &total, &used
	}
	r.Disks = MeasureDisks(ctx, diskPaths)
	return r
}

// MeasureDisks reads the filesystem of each path, in order.
func MeasureDisks(ctx context.Context, paths []string) []DiskUsage {
	out := make([]DiskUsage, 0, len(paths))
	var mounts []string
	if parts, err := disk.PartitionsWithContext(ctx, true); err == nil {
		for _, p := range parts {
			mounts = append(mounts, p.Mountpoint)
		}
	}
	for _, p := range paths {
		d := DiskUsage{Path: p, MountPoint: mountOf(p, mounts)}
		if u, err := disk.UsageWithContext(ctx, p); err == nil && u.Total > 0 {
			total, used := u.Total, u.Used
			d.Total, d.Used = &total, &used
		}
		out = append(out, d)
	}
	return out
}

// mountOf returns the longest mount point that holds path.
func mountOf(path string, mounts []string) string {
	path = filepath.Clean(path)
	best := ""
	for _, m := range mounts {
		m = filepath.Clean(m)
		inside := m == "/" || path == m || strings.HasPrefix(path, m+string(filepath.Separator))
		if inside && len(m) > len(best) {
			best = m
		}
	}
	return best
}

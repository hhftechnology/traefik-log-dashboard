//go:build unix

package system

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// fakeCommand puts a shell script called name in front of PATH, so the
// macOS and Windows readers can be checked on any Unix host.
func fakeCommand(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil { //nolint:gosec // a script has to be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func inPercent(v float64) bool { return v >= 0 && v <= 100 }

func TestMacOSCPU(t *testing.T) {
	for _, tc := range []struct {
		name, script, model string
		cores               int
		speed               float64
	}{
		{"intel", `case "$2" in
machdep.cpu.brand_string) echo "Example Intel CPU";;
hw.ncpu) echo 12;;
hw.cpufrequency_max) echo 2600000000;;
esac`, "Example Intel CPU", 12, 2600},
		{"older name of the frequency", `case "$2" in
machdep.cpu.brand_string) echo "Example Intel CPU";;
hw.ncpu) echo 4;;
hw.cpufrequency) echo 1800000000;;
*) exit 1;;
esac`, "Example Intel CPU", 4, 1800},
		{"nothing readable", "exit 1", "Unknown", runtime.NumCPU(), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCommand(t, "sysctl", tc.script)
			got, err := getCPUInfoMacOS()
			if err != nil {
				t.Fatal(err)
			}
			if got.Model != tc.model || got.Cores != tc.cores || got.Speed != tc.speed || !inPercent(got.UsagePercent) {
				t.Errorf("got %+v, want %s, %d cores at %v MHz", got, tc.model, tc.cores, tc.speed)
			}
		})
	}
}

func TestWindowsCPU(t *testing.T) {
	fakeCommand(t, "wmic", `printf 'Node,MaxClockSpeed,Name,NumberOfCores\nHOST,3400,Example CPU,8\n'`)
	got, err := getCPUInfoWindows()
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "Example CPU" || got.Cores != 8 || got.Speed != 3400 || !inPercent(got.UsagePercent) {
		t.Errorf("got %+v", got)
	}
	fakeCommand(t, "wmic", "exit 1")
	if _, err := getCPUInfoWindows(); err == nil {
		t.Error("a failing wmic gave no error")
	}
}

func TestLinuxCPU(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		cores        int
	}{
		{"physical cores", `printf 'processor\t: 0\nmodel name\t: Example CPU\ncpu MHz\t\t: 2100.5\ncpu cores\t: 2\nprocessor\t: 1\n'`, 2},
		{"logical cores only", `printf 'processor\t: 0\nmodel name\t: Example CPU\ncpu MHz\t\t: 2100.5\nprocessor\t: 1\nprocessor\t: 2\n'`, 3},
		{"no core lines", `printf 'model name\t: Example CPU\ncpu MHz\t\t: 2100.5\n'`, runtime.NumCPU()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeCommand(t, "cat", tc.script)
			got, err := getCPUInfoLinux()
			if err != nil {
				t.Fatal(err)
			}
			if got.Model != "Example CPU" || got.Cores != tc.cores || math.Abs(got.Speed-2100.5) > 0.01 {
				t.Errorf("got %+v, want %d cores at 2100.5 MHz", got, tc.cores)
			}
		})
	}
	fakeCommand(t, "cat", "exit 1")
	if _, err := getCPUInfoLinux(); err == nil {
		t.Error("an unreadable /proc/cpuinfo gave no error")
	}
}

func TestMeasureSystem(t *testing.T) {
	got, err := MeasureSystem("")
	if err != nil {
		t.Skipf("this host can't be measured: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, got.Timestamp); err != nil {
		t.Errorf("timestamp %q: %v", got.Timestamp, err)
	}
	if got.CPU.Cores < 1 || got.Memory.Total == 0 || got.Disk.Total == 0 || !inPercent(got.Memory.UsedPercent) || !inPercent(got.Disk.UsedPercent) {
		t.Errorf("measured %+v", got)
	}
	if _, err := MeasureSystem(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a disk path that does not exist gave no error")
	}
}

func TestUptimeUnreadable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc/uptime")
	}
	for name, script := range map[string]string{"command fails": "exit 1", "not a number": "echo soon"} {
		t.Run(name, func(t *testing.T) {
			fakeCommand(t, "cat", script)
			if up, err := getUptime(); err == nil {
				t.Errorf("uptime %d and no error", up)
			}
		})
	}
}

//go:build unix

package main

import (
	"syscall"
	"time"
)

// usage returns CPU time (user and system) and peak resident memory in KiB.
func usage() (time.Duration, int64) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, 0
	}
	cpu := time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	return cpu, int64(ru.Maxrss)
}

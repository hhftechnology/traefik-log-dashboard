//go:build linux

package archive

import "golang.org/x/sys/unix"

// VolumeSpace reports the free and total bytes of the volume holding dir,
// as an unprivileged process may use them.
func VolumeSpace(dir string) DiskFunc {
	return func() (uint64, uint64, bool) {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err != nil || st.Bsize <= 0 {
			return 0, 0, false
		}
		bsize := uint64(st.Bsize)
		return st.Bavail * bsize, st.Blocks * bsize, true
	}
}

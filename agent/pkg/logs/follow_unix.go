//go:build unix

package logs

import (
	"os"
	"syscall"
)

// keyOf returns the file's device and inode.
func keyOf(fi os.FileInfo) fileKey {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileKey{}
	}
	return fileKey{dev: uint64(st.Dev), ino: st.Ino} //nolint:gosec,unconvert // device numbers are never negative; Dev is not uint64 on every system
}

//go:build !unix

package logs

import "os"

// keyOf has no device and inode to report here; the follower compares open
// files with os.SameFile instead.
func keyOf(os.FileInfo) fileKey { return fileKey{} }

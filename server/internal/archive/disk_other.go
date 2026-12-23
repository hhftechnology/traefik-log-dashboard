//go:build !linux

package archive

// VolumeSpace cannot read the volume's space on this system; the archive
// then keeps only to its byte budget.
func VolumeSpace(string) DiskFunc {
	return func() (uint64, uint64, bool) { return 0, 0, false }
}

//go:build unix

package sweep

import "syscall"

// DiskFree returns available and total bytes on the filesystem holding dir; ok is false if it cannot be read.
func DiskFree(dir string) (free, total int64, ok bool) {
	if dir == "" {
		return 0, 0, false
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, false
	}
	if st.Bsize <= 0 {
		return 0, 0, false
	}
	free = int64(st.Bavail) * int64(st.Bsize)
	total = int64(st.Blocks) * int64(st.Bsize)
	if free < 0 || total <= 0 {
		return 0, 0, false
	}
	return free, total, true
}

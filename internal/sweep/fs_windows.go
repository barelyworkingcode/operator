//go:build windows

package sweep

import (
	"syscall"
	"unsafe"
)

var procGetDiskFreeSpaceExW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// DiskFree returns available and total bytes on the filesystem holding dir; ok is false if it cannot be read.
func DiskFree(dir string) (free, total int64, ok bool) {
	if dir == "" {
		return 0, 0, false
	}
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, false
	}
	var avail, tot, totFree uint64
	r, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&tot)),
		uintptr(unsafe.Pointer(&totFree)),
	)
	if r == 0 || int64(avail) < 0 || int64(tot) <= 0 {
		return 0, 0, false
	}
	return int64(avail), int64(tot), true
}

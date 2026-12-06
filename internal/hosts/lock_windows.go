//go:build windows

package hosts

import (
	"os"
	"syscall"
	"unsafe"
)

var procLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const lockfileExclusive = 0x2

func lockFd(f *os.File) error {
	var ol syscall.Overlapped
	r, _, e := procLockFileEx.Call(f.Fd(), uintptr(lockfileExclusive), 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r == 0 {
		return e
	}
	return nil
}

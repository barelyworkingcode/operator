//go:build darwin || linux

package hosts

import (
	"os"
	"syscall"
)

func lockFd(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			return err
		}
	}
}

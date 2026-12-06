//go:build darwin || linux

package node

import (
	"fmt"
	"os"
	"syscall"
)

func platformCheck() error { return nil }

// lockFd takes an exclusive flock on f. With wait false it fails at once when another holder has it.
func lockFd(f *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if err != syscall.EINTR {
			return err
		}
	}
}

func lockBusy(err error) bool { return err == syscall.EWOULDBLOCK }

func protectPath(path string, mode os.FileMode) error { return os.Chmod(path, mode) }

func checkStaleSocket(fi os.FileInfo, sock string) error {
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket", sock)
	}
	return nil
}

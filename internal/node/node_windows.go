package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const MaxSocketPath = 107

func platformCheck() error { return nil }

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procInJob        = kernel32.NewProc("IsProcessInJob")
	procCurrentProc  = kernel32.NewProc("GetCurrentProcess")
	procSetStd       = kernel32.NewProc("SetStdHandle")
	errLockViolation = syscall.Errno(33) // ERROR_LOCK_VIOLATION
)

const (
	lockfileFailImmediately = 0x1
	lockfileExclusive       = 0x2
)

// lockFd takes an exclusive LockFileEx lock on f. With wait false it fails at once when another
// holder has it. The lock lasts until the file closes, or the process ends.
func lockFd(f *os.File, wait bool) error {
	flags := uintptr(lockfileExclusive)
	if !wait {
		flags |= lockfileFailImmediately
	}
	var ol syscall.Overlapped
	r, _, e := procLockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r == 0 {
		return e
	}
	return nil
}

func lockBusy(err error) bool { return errors.Is(err, errLockViolation) }

func protectPath(string, os.FileMode) error      { return nil }
func checkStaleSocket(os.FileInfo, string) error { return nil }

// RedirectOutput points stdout and stderr at <state>/node/err.log: a process WMI starts has none.
func RedirectOutput(stateDir string) error {
	p := filepath.Join(dirPath(stateDir), errLogFile)
	if err := os.MkdirAll(dirPath(stateDir), dirMode); err != nil {
		return fmt.Errorf("create %s: %w", dirPath(stateDir), err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", p, err)
	}
	h := syscall.Handle(f.Fd())
	if err := setStdHandle(syscall.STD_OUTPUT_HANDLE, h); err != nil {
		f.Close()
		return fmt.Errorf("point stdout at %s: %w", p, err)
	}
	if err := setStdHandle(syscall.STD_ERROR_HANDLE, h); err != nil {
		f.Close()
		return fmt.Errorf("point stderr at %s: %w", p, err)
	}
	os.Stdout, os.Stderr = f, f
	return nil
}

// InJob reports whether this process runs inside a job object, which may carry limits.
func InJob() bool {
	self, _, _ := procCurrentProc.Call()
	var in int32
	r, _, _ := procInJob.Call(self, 0, uintptr(unsafe.Pointer(&in)))
	return r != 0 && in != 0
}

func setStdHandle(which int, h syscall.Handle) error {
	r, _, err := procSetStd.Call(uintptr(which), uintptr(h))
	if r == 0 {
		return err
	}
	return nil
}

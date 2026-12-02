//go:build windows

package projecthost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// LockFile is the name of the launch lock in the state folder.
const LockFile = "launch.lock"

var procLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const (
	lockfileFailImmediately = 0x1
	lockfileExclusive       = 0x2
)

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

func openLock(stateDir string) (*os.File, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", stateDir, err)
	}
	path := filepath.Join(stateDir, LockFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return f, nil
}

// Lock takes <state>/launch.lock and blocks until it is free or ctx ends. The system drops the lock
// when the process ends, so a crashed launch never leaves it held.
func Lock(ctx context.Context, stateDir string) (unlock func(), err error) {
	f, err := openLock(stateDir)
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- lockFd(f, true) }()
	select {
	case err := <-done:
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
		}
		return func() { f.Close() }, nil
	case <-ctx.Done():
		go func() { <-done; f.Close() }()
		return nil, ctx.Err()
	}
}

// TryLock takes the lock when it is free. ok is false when a launch holds it, and also when the lock
// cannot be opened.
func TryLock(stateDir string) (unlock func(), ok bool) {
	f, err := openLock(stateDir)
	if err != nil {
		return nil, false
	}
	if err := lockFd(f, false); err != nil {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true
}

//go:build darwin || linux

package projecthost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// LockFile is the name of the launch lock in the state folder.
const LockFile = "launch.lock"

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

// Lock takes <state>/launch.lock and blocks until it is free or ctx ends. The kernel drops the lock
// when the process dies, so a crashed launch never leaves it held.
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
		// A blocked lock call cannot be interrupted; the goroutine frees the file when it ends.
		go func() { <-done; f.Close() }()
		return nil, ctx.Err()
	}
}

// TryLock takes the lock when it is free. ok is false when a launch holds it, and also when the lock
// cannot be opened: a caller that only skips work while a launch runs then skips it.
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

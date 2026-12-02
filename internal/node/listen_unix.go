//go:build darwin || linux

package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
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

// Listen takes node.lock, removes a socket a dead node left, binds, and records the node.
// ErrRunning when another node holds the lock.
func Listen(stateDir string) (net.Listener, error) {
	sock, err := SocketPath(stateDir)
	if err != nil {
		return nil, err
	}
	dir := dirPath(stateDir)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return nil, fmt.Errorf("protect %s: %w", dir, err)
	}
	lock, err := lockFile(context.Background(), filepath.Join(dir, nodeLockFile), false)
	if errors.Is(err, errLocked) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	ln, err := bind(sock)
	if err == nil {
		err = record(stateDir, sock)
		if err != nil {
			ln.Close()
		}
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return &listener{UnixListener: ln, lock: lock}, nil
}

func bind(sock string) (*net.UnixListener, error) {
	if fi, err := os.Lstat(sock); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", sock)
		}
		if err := os.Remove(sock); err != nil {
			return nil, fmt.Errorf("remove the stale socket %s: %w", sock, err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("bind %s: %w", sock, err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("protect %s: %w", sock, err)
	}
	return ln, nil
}

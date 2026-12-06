package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/buildinfo"
)

var errLocked = errors.New("lock is held")

// lockFile takes an exclusive lock on path. With wait false it returns errLocked at once when
// another holder has it. The lock lasts until the file closes.
func lockFile(ctx context.Context, path string, wait bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if !wait {
		if err := lockFd(f, false); err != nil {
			f.Close()
			if lockBusy(err) {
				return nil, errLocked
			}
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		return f, nil
	}
	done := make(chan error, 1)
	go func() { done <- lockFd(f, true) }()
	select {
	case err := <-done:
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		return f, nil
	case <-ctx.Done():
		// A blocked lock call cannot be interrupted; the goroutine frees the file when it ends.
		go func() { <-done; f.Close() }()
		return nil, ctx.Err()
	}
}

type listener struct {
	*net.UnixListener
	lock *os.File
}

// Close closes the socket and frees node.lock.
func (l *listener) Close() error {
	err := l.UnixListener.Close()
	if lerr := l.lock.Close(); err == nil {
		err = lerr
	}
	return err
}

func record(stateDir, sock string) error {
	exe, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	b, err := json.Marshal(Info{
		PID: os.Getpid(), Socket: sock, StartedAt: time.Now().UTC(),
		OpVersion: buildinfo.Version, Commit: buildinfo.Commit, Exe: exe,
	})
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dirPath(stateDir), infoFile), append(b, '\n'), 0o600)
}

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
	if err := protectPath(dir, dirMode); err != nil {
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
		if err = record(stateDir, sock); err != nil {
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
		if err := checkStaleSocket(fi, sock); err != nil {
			return nil, err
		}
		if err := os.Remove(sock); err != nil {
			return nil, fmt.Errorf("remove the stale socket %s: %w", sock, err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("bind %s: %w", sock, err)
	}
	if err := protectPath(sock, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("protect %s: %w", sock, err)
	}
	return ln, nil
}

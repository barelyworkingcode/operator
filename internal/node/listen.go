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

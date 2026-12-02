package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"
)

// Attach dials the running node. When none answers it waits for node.json to appear and dials
// again, and it never starts a node. ctx bounds the wait; the error then wraps ErrNotRunning.
func Attach(ctx context.Context, stateDir string) (*net.UnixConn, error) {
	conn, err := Dial(ctx, stateDir)
	if !errors.Is(err, ErrNotRunning) {
		return conn, err
	}
	dir := dirPath(stateDir)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("watch %s: %w", dir, err)
	}
	// A non-blocking descriptor joins the runtime poller, so a deadline wakes a pending Read.
	ino := os.NewFile(uintptr(fd), "inotify")
	defer ino.Close()
	if _, err := syscall.InotifyAddWatch(fd, dir, syscall.IN_CREATE|syscall.IN_MOVED_TO); err != nil {
		return nil, fmt.Errorf("watch %s: %w", dir, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = ino.SetReadDeadline(time.Now()) })
	defer stop()
	// The node may have come up between the first dial and the watch.
	if conn, err = Dial(ctx, stateDir); !errors.Is(err, ErrNotRunning) {
		return conn, err
	}
	buf := make([]byte, 4096)
	for {
		if _, err := ino.Read(buf); err != nil {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("%w: waited for %s: %v", ErrNotRunning, dir, ctx.Err())
			}
			return nil, fmt.Errorf("watch %s: %w", dir, err)
		}
		if conn, err = Dial(ctx, stateDir); !errors.Is(err, ErrNotRunning) {
			return conn, err
		}
	}
}

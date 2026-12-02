package transport

import (
	"context"
	"fmt"
	"io"
	"net"
	"runtime"
	"time"

	"barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/state"
)

// local runs the running op itself, so a local host always has a matching op.
type local struct {
	self string
	dial DialNode
}

func (local) Kind() string { return "local" }

func (local) Platform(context.Context) (Platform, error) {
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}, nil
}

func (l local) Install(context.Context, io.Reader, string) (Installed, error) {
	return Installed{Path: l.self}, nil
}

// Dial connects to this machine's node.
func (l local) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	stateDir, err := state.Dir()
	if err != nil {
		return nil, err
	}
	conn, err := l.dial(ctx, stateDir)
	if err != nil {
		return nil, fmt.Errorf("connect to the node: %w", err)
	}
	return sockConn{conn}, nil
}

const closeDrain = 5 * time.Second

// sockConn ends the way a pipe does: the node answers what it has read, then closes.
type sockConn struct{ *net.UnixConn }

func (c sockConn) Close() error {
	_ = c.CloseWrite()
	// A node that is hung never closes its end; wait a bounded time for the drain.
	_ = c.SetReadDeadline(time.Now().Add(closeDrain))
	_, _ = io.Copy(io.Discard, c.UnixConn)
	return c.UnixConn.Close()
}

// PeerPID is the pid of the node at the far end, or 0.
func (c sockConn) PeerPID() int {
	pid, err := proc.PeerPID(c.UnixConn)
	if err != nil {
		return 0
	}
	return pid
}

package transport

import (
	"context"
	"io"
	"runtime"
)

// NodeSocket is the transport over a node's own socket: it dials the node and starts nothing.
func NodeSocket(stateDir string, dial DialNode) Transport {
	return nodeSocket{stateDir, dial}
}

type nodeSocket struct {
	stateDir string
	dial     DialNode
}

func (nodeSocket) Kind() string { return "local" }

func (nodeSocket) Platform(context.Context) (Platform, error) {
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}, nil
}

func (nodeSocket) Install(context.Context, io.Reader, string) (Installed, error) {
	return Installed{}, nil
}

func (t nodeSocket) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	c, err := t.dial(ctx, t.stateDir)
	if err != nil {
		return nil, err
	}
	return c, nil
}

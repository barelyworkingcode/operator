//go:build !linux

package node

import (
	"context"
	"net"
)

// Attach dials once off Linux: only a container runs a node as its main process.
func Attach(ctx context.Context, stateDir string) (*net.UnixConn, error) {
	return Dial(ctx, stateDir)
}

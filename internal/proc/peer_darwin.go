//go:build darwin

package proc

import (
	"fmt"
	"net"
	"syscall"
)

const (
	solLocal     = 0 // SOL_LOCAL
	localPeerPID = 2 // LOCAL_PEERPID
)

// PeerPID is the pid of the process at the other end of c, from LOCAL_PEERPID.
func PeerPID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("read the peer of a connection: %w", err)
	}
	var pid int
	var gerr error
	if err := raw.Control(func(fd uintptr) {
		pid, gerr = syscall.GetsockoptInt(int(fd), solLocal, localPeerPID)
	}); err != nil {
		return 0, fmt.Errorf("read the peer of a connection: %w", err)
	}
	if gerr != nil {
		return 0, fmt.Errorf("read the peer of a connection: %w", gerr)
	}
	return pid, nil
}

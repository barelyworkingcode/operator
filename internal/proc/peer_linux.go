//go:build linux

package proc

import (
	"fmt"
	"net"
	"syscall"
)

// PeerPID is the pid of the process at the other end of c, from SO_PEERCRED.
func PeerPID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("read the peer of a connection: %w", err)
	}
	var cred *syscall.Ucred
	var gerr error
	if err := raw.Control(func(fd uintptr) {
		cred, gerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, fmt.Errorf("read the peer of a connection: %w", err)
	}
	if gerr != nil {
		return 0, fmt.Errorf("read the peer of a connection: %w", gerr)
	}
	return int(cred.Pid), nil
}

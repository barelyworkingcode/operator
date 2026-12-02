//go:build windows

package proc

import "net"

// PeerPID has no answer on Windows.
func PeerPID(*net.UnixConn) (int, error) { return 0, ErrNoPeerPID }

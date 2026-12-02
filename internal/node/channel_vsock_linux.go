package node

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// AF_VSOCK through the syscall package, which has no sockaddr for it: linux/vm_sockets.h.
const (
	afVsock      = 40
	vmaddrCIDAny = 0xFFFFFFFF
)

type sockaddrVM struct {
	family    uint16
	reserved1 uint16
	port      uint32
	cid       uint32
	flags     uint8
	zero      [3]uint8
}

// vsockListener accepts on an AF_VSOCK socket through the runtime's poller, so Close ends a pending accept.
type vsockListener struct{ f *os.File }

// listenVsock listens on port for any CID: the host reaches it through the VMM's vsock socket.
func listenVsock(port uint32) (channelListener, error) {
	fd, err := syscall.Socket(afVsock, syscall.SOCK_STREAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open an AF_VSOCK socket: %w", err)
	}
	sa := sockaddrVM{family: afVsock, port: port, cid: vmaddrCIDAny}
	if _, _, e := syscall.Syscall(syscall.SYS_BIND, uintptr(fd), uintptr(unsafe.Pointer(&sa)), unsafe.Sizeof(sa)); e != 0 {
		syscall.Close(fd)
		return nil, fmt.Errorf("bind vsock port %d: %w", port, e)
	}
	if err := syscall.Listen(fd, 16); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("listen on vsock port %d: %w", port, err)
	}
	return vsockListener{os.NewFile(uintptr(fd), fmt.Sprintf("vsock:%d", port))}, nil
}

func (l vsockListener) accept() (channelConn, error) {
	rc, err := l.f.SyscallConn()
	if err != nil {
		return nil, err
	}
	for {
		var nfd uintptr
		var errno syscall.Errno
		// syscall.Accept4 would close the new socket: it cannot name an AF_VSOCK peer. No address is asked for.
		err = rc.Read(func(fd uintptr) bool {
			nfd, _, errno = syscall.Syscall6(syscall.SYS_ACCEPT4, fd, 0, 0, syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0, 0)
			return errno != syscall.EAGAIN
		})
		switch {
		case err != nil:
			return nil, err
		case errno == syscall.ECONNABORTED || errno == syscall.EINTR:
			continue // a peer that left before the accept, or a signal: not the end of the listener
		case errno != 0:
			return nil, errno
		}
		return os.NewFile(nfd, "vsock-conn"), nil
	}
}

func (l vsockListener) Close() error { return l.f.Close() }

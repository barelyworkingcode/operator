package term

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	tiocPtyGrant = 0x20007454
	tiocPtyUnlk  = 0x20007452
	tiocPtyGname = 0x40807453
)

func openPair() (master, slave *os.File, err error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	var name [128]byte
	for _, step := range []struct {
		req uintptr
		arg unsafe.Pointer
	}{{tiocPtyGrant, nil}, {tiocPtyUnlk, nil}, {tiocPtyGname, unsafe.Pointer(&name[0])}} {
		if err := ioctlFile(m, step.req, step.arg); err != nil {
			m.Close()
			return nil, nil, err
		}
	}
	n := 0
	for n < len(name) && name[n] != 0 {
		n++
	}
	s, err := os.OpenFile(string(name[:n]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		m.Close()
		return nil, nil, err
	}
	return m, s, nil
}

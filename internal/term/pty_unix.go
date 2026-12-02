//go:build darwin || linux

package term

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

type Pty struct{ master *os.File }

type winsize struct{ Row, Col, X, Y uint16 }

func Start(cmd *exec.Cmd, size Size) (*Pty, error) {
	master, slave, err := openPair()
	if err != nil {
		return nil, fmt.Errorf("open pty: %w", err)
	}
	p := &Pty{master: master}
	if err := p.Resize(size); err != nil {
		master.Close()
		slave.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	cmd.SysProcAttr.Ctty = 0
	err = cmd.Start()
	slave.Close()
	if err != nil {
		master.Close()
		return nil, fmt.Errorf("start %s on pty: %w", cmd.Path, err)
	}
	return p, nil
}

func (p *Pty) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if errors.Is(err, syscall.EIO) {
		err = io.EOF
	}
	return n, err
}

func (p *Pty) Write(b []byte) (int, error) { return p.master.Write(b) }

func (p *Pty) Resize(size Size) error {
	ws := winsize{Row: size.Rows, Col: size.Cols}
	if err := ioctlFile(p.master, syscall.TIOCSWINSZ, unsafe.Pointer(&ws)); err != nil {
		return fmt.Errorf("set pty size %dx%d: %w", size.Cols, size.Rows, err)
	}
	return nil
}

func (p *Pty) Close() error { return p.master.Close() }

func ioctl(fd, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// Fd would switch the file to blocking mode, and Close would then wait for a blocked Read.
func ioctlFile(f *os.File, req uintptr, arg unsafe.Pointer) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var ierr error
	if err := rc.Control(func(fd uintptr) { ierr = ioctl(fd, req, arg) }); err != nil {
		return err
	}
	return ierr
}

//go:build darwin || linux

package term

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"unsafe"
)

type Mode struct{ t syscall.Termios }

func IsTerminal(f *os.File) bool {
	var t syscall.Termios
	return ioctlFile(f, getTermios, unsafe.Pointer(&t)) == nil
}

func GetSize(f *os.File) (Size, error) {
	var ws winsize
	if err := ioctlFile(f, syscall.TIOCGWINSZ, unsafe.Pointer(&ws)); err != nil {
		return Size{}, fmt.Errorf("get terminal size: %w", err)
	}
	return Size{Cols: ws.Col, Rows: ws.Row}, nil
}

func MakeRaw(f *os.File) (*Mode, error) {
	var old syscall.Termios
	if err := ioctlFile(f, getTermios, unsafe.Pointer(&old)); err != nil {
		return nil, fmt.Errorf("read terminal mode: %w", err)
	}
	raw := old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if err := ioctlFile(f, setTermios, unsafe.Pointer(&raw)); err != nil {
		return nil, fmt.Errorf("set raw mode: %w", err)
	}
	return &Mode{t: old}, nil
}

func Restore(f *os.File, m *Mode) error {
	if m == nil {
		return errors.New("restore terminal mode: no saved mode")
	}
	if err := ioctlFile(f, setTermios, unsafe.Pointer(&m.t)); err != nil {
		return fmt.Errorf("restore terminal mode: %w", err)
	}
	return nil
}

// EchoOff turns terminal echo off and returns the call that puts the saved mode back.
func EchoOff(f *os.File) (restore func(), err error) {
	var saved syscall.Termios
	if err := ioctlFile(f, getTermios, unsafe.Pointer(&saved)); err != nil {
		return nil, fmt.Errorf("cannot read the terminal settings: %v", err)
	}
	quiet := saved
	quiet.Lflag &^= syscall.ECHO
	if err := ioctlFile(f, setTermios, unsafe.Pointer(&quiet)); err != nil {
		return nil, fmt.Errorf("cannot turn the terminal echo off: %v", err)
	}
	return func() { _ = ioctlFile(f, setTermios, unsafe.Pointer(&saved)) }, nil
}

// AttachInput gives the bytes typed at the terminal f and one value per SIGWINCH. stop ends
// the resize delivery and never closes f.
func AttachInput(f *os.File) (keys io.Reader, resized <-chan struct{}, stop func()) {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGWINCH)
	out := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sigs:
				select {
				case out <- struct{}{}:
				default:
				}
			case <-done:
				return
			}
		}
	}()
	return f, out, func() {
		signal.Stop(sigs)
		close(done)
	}
}

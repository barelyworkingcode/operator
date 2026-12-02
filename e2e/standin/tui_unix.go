//go:build darwin || linux

package main

import (
	"os"
	"os/signal"
	"syscall"
	"unsafe"
)

// stdinSize reads the size of stdin's terminal with TIOCGWINSZ.
func stdinSize() (termSize, error) {
	var ws struct{ Rows, Cols, X, Y uint16 }
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, 0, syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws)))
	if e != 0 {
		return termSize{}, e
	}
	return termSize{ws.Cols, ws.Rows}, nil
}

func stdinIsTerminal() bool {
	_, err := stdinSize()
	return err == nil
}

// onResize calls fn, on its own goroutine, after each SIGWINCH.
func onResize(fn func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	go func() {
		for range ch {
			fn()
		}
	}()
}

func openInput() lineSource { return stdinLines() }

// watchResize calls fn after each window-size change (SIGWINCH).
func watchResize(fn func()) { onResize(fn) }

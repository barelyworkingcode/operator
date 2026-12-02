//go:build windows

package main

import (
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const (
	enableWindowInput   = 0x0008
	enableExtendedFlags = 0x0080
	enableVTProcessing  = 0x0004
	keyEvent            = 0x0001
	windowBufferSizeEvt = 0x0004
	stdInputHandle      = 0xFFFFFFF6 // STD_INPUT_HANDLE, -10
	stdOutputHandle     = 0xFFFFFFF5 // STD_OUTPUT_HANDLE, -11
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode      = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode      = kernel32.NewProc("SetConsoleMode")
	procGetScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procReadConsoleInput    = kernel32.NewProc("ReadConsoleInputW")
	procGetStdHandle        = kernel32.NewProc("GetStdHandle")

	resizeFn func()
)

func stdHandle(which uintptr) uintptr {
	h, _, _ := procGetStdHandle.Call(which)
	return h
}

// stdinSize reads the visible window of the console's screen buffer.
func stdinSize() (termSize, error) {
	var info struct {
		SizeX, SizeY     int16
		CursorX, CursorY int16
		Attributes       uint16
		Left, Top        int16
		Right, Bottom    int16
		MaxX, MaxY       int16
	}
	r, _, e := procGetScreenBufferInfo.Call(stdHandle(stdOutputHandle), uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return termSize{}, e
	}
	return termSize{uint16(info.Right - info.Left + 1), uint16(info.Bottom - info.Top + 1)}, nil
}

func stdinIsTerminal() bool {
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(stdHandle(stdInputHandle), uintptr(unsafe.Pointer(&mode)))
	return r != 0
}

// onResize sets the function that each buffer-size event calls, on the input reader's goroutine.
func onResize(fn func()) { resizeFn = fn }

// consoleLines reads console input records. The console is not cooked, and ctrl-c is a key, as
// in the real tool.
type consoleLines struct {
	h      uintptr
	line   []rune
	text   string
	high   uint16 // a high surrogate waiting for its pair
	lastCR bool
}

func openInput() lineSource {
	h := stdHandle(stdInputHandle)
	procSetConsoleMode.Call(h, enableWindowInput|enableExtendedFlags)
	out := stdHandle(stdOutputHandle)
	var mode uint32
	if r, _, _ := procGetConsoleMode.Call(out, uintptr(unsafe.Pointer(&mode))); r != 0 {
		procSetConsoleMode.Call(out, uintptr(mode|enableVTProcessing))
	}
	return &consoleLines{h: h}
}

func (c *consoleLines) Text() string { return c.text }

// Scan returns after each Enter. A buffer-size event calls the resize function on the way.
func (c *consoleLines) Scan() bool {
	for {
		var rec struct {
			Type  uint16
			_     uint16
			Event [16]byte
		}
		var n uint32
		r, _, _ := procReadConsoleInput.Call(c.h, uintptr(unsafe.Pointer(&rec)), 1, uintptr(unsafe.Pointer(&n)))
		if r == 0 {
			return false
		}
		switch rec.Type {
		case windowBufferSizeEvt:
			if resizeFn != nil {
				resizeFn()
			}
		case keyEvent:
			down := *(*int32)(unsafe.Pointer(&rec.Event[0]))
			repeat := *(*uint16)(unsafe.Pointer(&rec.Event[4]))
			ch := *(*uint16)(unsafe.Pointer(&rec.Event[10]))
			if down == 0 || ch == 0 {
				continue
			}
			if repeat == 0 {
				repeat = 1
			}
			for i := uint16(0); i < repeat; i++ {
				if c.char(ch) {
					return true
				}
			}
		}
	}
}

// char adds one UTF-16 unit to the line. It is true when Enter ends the line.
func (c *consoleLines) char(ch uint16) bool {
	lastCR := c.lastCR
	c.lastCR = false
	switch {
	case ch == '\r':
		c.lastCR = true
		return c.finish()
	case ch == '\n':
		if lastCR {
			return false
		}
		return c.finish()
	case ch == '\b' || ch == 0x7f:
		if len(c.line) > 0 {
			c.line = c.line[:len(c.line)-1]
		}
	case ch < 0x20:
	case utf16.IsSurrogate(rune(ch)):
		if c.high != 0 {
			if r := utf16.DecodeRune(rune(c.high), rune(ch)); r != utf8.RuneError {
				c.line = append(c.line, r)
			}
			c.high = 0
		} else {
			c.high = ch
		}
	default:
		c.line = append(c.line, rune(ch))
	}
	return false
}

func (c *consoleLines) finish() bool {
	c.text, c.line, c.high = string(c.line), c.line[:0], 0
	return true
}

// watchResize calls fn after each change of the console's visible size. The plain terminal
// stand-in reads its input with os.Stdin, so no buffer-size input record reaches it (those come
// only through consoleLines.Scan, which the TUI stand-in uses): it watches the size itself.
func watchResize(fn func()) {
	last, _ := stdinSize()
	go func() {
		for {
			time.Sleep(25 * time.Millisecond)
			if now, err := stdinSize(); err == nil && now != last {
				last = now
				fn()
			}
		}
	}()
}

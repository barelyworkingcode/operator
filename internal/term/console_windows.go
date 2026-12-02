package term

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const (
	enableProcessedInput  = 0x0001
	enableLineInput       = 0x0002
	enableEchoInput       = 0x0004
	enableWindowInput     = 0x0008
	enableMouseInput      = 0x0010
	enableQuickEdit       = 0x0040
	enableExtendedFlags   = 0x0080
	enableVirtualInput    = 0x0200
	enableVTProcessing    = 0x0004
	disableNewlineReturn  = 0x0008
	keyEvent              = 0x0001
	windowBufferSizeEvent = 0x0004
	recordsPerRead        = 64
)

var (
	consoleDLL              = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode      = consoleDLL.NewProc("GetConsoleMode")
	procSetConsoleMode      = consoleDLL.NewProc("SetConsoleMode")
	procGetScreenBufferInfo = consoleDLL.NewProc("GetConsoleScreenBufferInfo")
	procReadConsoleInputW   = consoleDLL.NewProc("ReadConsoleInputW")
	errNoSavedMode          = errors.New("restore terminal mode: no saved mode")
)

func getMode(h syscall.Handle) (uint32, error) {
	var m uint32
	if r, _, e := procGetConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&m))); r == 0 {
		return 0, e
	}
	return m, nil
}

func setMode(h syscall.Handle, m uint32) error {
	if r, _, e := procSetConsoleMode.Call(uintptr(h), uintptr(m)); r == 0 {
		return e
	}
	return nil
}

// IsTerminal is true when GetConsoleMode succeeds on f; NUL and other character devices are not.
func IsTerminal(f *os.File) bool {
	_, err := getMode(syscall.Handle(f.Fd()))
	return err == nil
}

// outputHandle is stdout when it is a console, else a handle on CONOUT$ that the caller closes.
func outputHandle() (h syscall.Handle, owned bool, err error) {
	h = syscall.Handle(os.Stdout.Fd())
	if _, err := getMode(h); err == nil {
		return h, false, nil
	}
	name, _ := syscall.UTF16PtrFromString("CONOUT$")
	h, err = syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, false, err
	}
	return h, true, nil
}

// GetSize reads the visible window of the console's screen buffer, not the buffer itself.
func GetSize(f *os.File) (Size, error) {
	h, owned, err := outputHandle()
	if err != nil {
		return Size{}, fmt.Errorf("get terminal size: %w", err)
	}
	if owned {
		defer syscall.CloseHandle(h)
	}
	var info struct {
		SizeX, SizeY     int16
		CursorX, CursorY int16
		Attributes       uint16
		Left, Top        int16
		Right, Bottom    int16
		MaxX, MaxY       int16
	}
	if r, _, e := procGetScreenBufferInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&info))); r == 0 {
		return Size{}, fmt.Errorf("get terminal size: %w", e)
	}
	return Size{Cols: uint16(info.Right - info.Left + 1), Rows: uint16(info.Bottom - info.Top + 1)}, nil
}

// Mode keeps the input and output modes from before MakeRaw.
type Mode struct {
	in, out         syscall.Handle
	inMode, outMode uint32
	ownsOut         bool
	restored        bool
}

// MakeRaw turns on window events and turns off line input, echo, processed input, quick edit
// and virtual terminal input; the output console gets virtual terminal processing. Virtual
// terminal input stays off because a ConPTY session then
// delivers each key as a win32-input-mode sequence, text that ctrl-] never matches and that
// the shell reads as typing once op has exited.
func MakeRaw(f *os.File) (*Mode, error) {
	in := syscall.Handle(f.Fd())
	inMode, err := getMode(in)
	if err != nil {
		return nil, fmt.Errorf("read terminal mode: %w", err)
	}
	out, owned, err := outputHandle()
	if err != nil {
		return nil, fmt.Errorf("read terminal mode: %w", err)
	}
	outMode, err := getMode(out)
	if err != nil {
		if owned {
			syscall.CloseHandle(out)
		}
		return nil, fmt.Errorf("read terminal mode: %w", err)
	}
	m := &Mode{in: in, out: out, inMode: inMode, outMode: outMode, ownsOut: owned}

	rawIn := (inMode | enableWindowInput | enableExtendedFlags) &^
		(enableVirtualInput | enableLineInput | enableEchoInput | enableProcessedInput | enableQuickEdit | enableMouseInput)
	if err := setMode(in, rawIn); err != nil {
		m.closeOut()
		return nil, fmt.Errorf("set raw mode: %w", err)
	}
	if err := setMode(out, outMode|enableVTProcessing|disableNewlineReturn); err != nil {
		_ = setMode(in, inMode)
		m.closeOut()
		return nil, fmt.Errorf("set raw mode: %w", err)
	}
	return m, nil
}

func (m *Mode) closeOut() {
	if m.ownsOut {
		syscall.CloseHandle(m.out)
		m.ownsOut = false
	}
}

// Restore sets both modes back. It can run twice.
func Restore(f *os.File, m *Mode) error {
	if m == nil {
		return errNoSavedMode
	}
	if m.restored {
		return nil
	}
	m.restored = true
	errIn := setMode(m.in, m.inMode)
	errOut := setMode(m.out, m.outMode)
	m.closeOut()
	if err := errors.Join(errIn, errOut); err != nil {
		return fmt.Errorf("restore terminal mode: %w", err)
	}
	return nil
}

// EchoOff turns echo off on the console input f and keeps line and processed input; the
// returned function sets the earlier mode back and can run twice.
func EchoOff(f *os.File) (restore func(), err error) {
	h := syscall.Handle(f.Fd())
	old, err := getMode(h)
	if err != nil {
		return nil, fmt.Errorf("cannot turn the terminal echo off: read terminal mode: %w", err)
	}
	if err := setMode(h, old&^enableEchoInput); err != nil {
		return nil, fmt.Errorf("cannot turn the terminal echo off: turn echo off: %w", err)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = setMode(h, old) }) }, nil
}

// ConsoleInput reads the console's input records: key-down characters as UTF-8, and a
// buffer-size event as a resize.
type ConsoleInput struct {
	h       syscall.Handle
	resized chan struct{}

	mu    sync.Mutex // one reader at a time
	units []uint16   // a high surrogate waits here for its pair
	out   []byte
}

func NewConsoleInput(f *os.File) *ConsoleInput {
	return &ConsoleInput{h: syscall.Handle(f.Fd()), resized: make(chan struct{}, 1)}
}

// Resized gets one value per buffer-size event; events pile up as one.
func (c *ConsoleInput) Resized() <-chan struct{} { return c.resized }

// Read blocks until a typed character or an error.
func (c *ConsoleInput) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.out) == 0 {
		if err := c.fill(); err != nil {
			return 0, err
		}
	}
	n := copy(b, c.out)
	c.out = c.out[n:]
	return n, nil
}

// fill reads one batch of records into c.out.
func (c *ConsoleInput) fill() error {
	// INPUT_RECORD: EventType (2), padding (2), a 16-byte union.
	var recs [recordsPerRead][20]byte
	var n uint32
	r, _, e := procReadConsoleInputW.Call(uintptr(c.h), uintptr(unsafe.Pointer(&recs[0])), recordsPerRead, uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return fmt.Errorf("read console input: %w", e)
	}
	for _, rec := range recs[:n] {
		switch binary.LittleEndian.Uint16(rec[0:2]) {
		case keyEvent:
			// KEY_EVENT_RECORD: KeyDown (4), RepeatCount (2), key code (2), scan code (2), char (2),
			// control key state (4).
			if binary.LittleEndian.Uint32(rec[4:8]) == 0 {
				continue
			}
			key := encodeKey(binary.LittleEndian.Uint16(rec[10:12]), binary.LittleEndian.Uint16(rec[14:16]), binary.LittleEndian.Uint32(rec[16:20]))
			for i := max(binary.LittleEndian.Uint16(rec[8:10]), 1); i > 0; i-- {
				c.units = append(c.units, key...)
			}
		case windowBufferSizeEvent:
			select {
			case c.resized <- struct{}{}:
			default:
			}
		}
	}
	c.flush()
	return nil
}

const (
	stateRightAlt  = 0x01
	stateLeftAlt   = 0x02
	stateRightCtrl = 0x04
	stateLeftCtrl  = 0x08
	stateShift     = 0x10
)

// vtKey is a key without a character: ESC [ param final, or ESC O final for F1 to F4 when
// plain. A letter final takes the parameter 1 when a modifier needs the slot.
type vtKey struct {
	param string
	final byte
	ss3   bool
}

var vtOfVirtualKey = map[uint16]vtKey{
	0x21: {"5", '~', false}, 0x22: {"6", '~', false}, 0x23: {"", 'F', false}, 0x24: {"", 'H', false},
	0x25: {"", 'D', false}, 0x26: {"", 'A', false}, 0x27: {"", 'C', false}, 0x28: {"", 'B', false},
	0x2D: {"2", '~', false}, 0x2E: {"3", '~', false},
	0x70: {"", 'P', true}, 0x71: {"", 'Q', true}, 0x72: {"", 'R', true}, 0x73: {"", 'S', true},
	0x74: {"15", '~', false}, 0x75: {"17", '~', false}, 0x76: {"18", '~', false}, 0x77: {"19", '~', false},
	0x78: {"20", '~', false}, 0x79: {"21", '~', false}, 0x7A: {"23", '~', false}, 0x7B: {"24", '~', false},
}

// encodeKey is the UTF-16 text a key-down record stands for, as a VT input stream would send
// it. Left ctrl with right alt is AltGr: the character passes as typed.
func encodeKey(vk, ch uint16, state uint32) []uint16 {
	altGr := state&stateLeftCtrl != 0 && state&stateRightAlt != 0
	shift := state&stateShift != 0
	alt := !altGr && state&(stateLeftAlt|stateRightAlt) != 0
	ctrl := !altGr && state&(stateLeftCtrl|stateRightCtrl) != 0
	mod := 1
	if shift {
		mod += 1
	}
	if alt {
		mod += 2
	}
	if ctrl {
		mod += 4
	}

	var seq []byte
	if k, ok := vtOfVirtualKey[vk]; ok {
		switch {
		case mod > 1 && k.param == "":
			seq = fmt.Appendf(nil, "\x1b[1;%d%c", mod, k.final)
		case mod > 1:
			seq = fmt.Appendf(nil, "\x1b[%s;%d%c", k.param, mod, k.final)
		case k.ss3:
			seq = []byte{0x1b, 'O', k.final}
		default:
			seq = fmt.Appendf(nil, "\x1b[%s%c", k.param, k.final)
		}
		return toUnits(seq)
	}
	switch {
	case vk == 0x09 && shift:
		return toUnits([]byte("\x1b[Z"))
	case vk == 0x08:
		ch = 0x7f
	case vk == 0x20 && ctrl:
		ch = 0
	case ch == 0:
		return nil
	}
	if alt {
		return []uint16{0x1b, ch}
	}
	return []uint16{ch}
}

func toUnits(b []byte) []uint16 {
	u := make([]uint16, len(b))
	for i, c := range b {
		u[i] = uint16(c)
	}
	return u
}

// flush turns the complete UTF-16 units into bytes; a trailing high surrogate stays.
func (c *ConsoleInput) flush() {
	ready := c.units
	if k := len(ready); k > 0 && ready[k-1] >= 0xD800 && ready[k-1] < 0xDC00 {
		ready = ready[:k-1]
	}
	for _, r := range utf16.Decode(ready) {
		c.out = utf8.AppendRune(c.out, r)
	}
	c.units = append(c.units[:0], c.units[len(ready):]...)
}

// AttachInput gives the console's typed bytes and one value per buffer-size event. stop has
// nothing to end: the console input is read only while someone reads keys. It never closes f.
func AttachInput(f *os.File) (keys io.Reader, resized <-chan struct{}, stop func()) {
	in := NewConsoleInput(f)
	return in, in.Resized(), func() {}
}

//go:build windows

package term

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"barelyworkingcode/operator/internal/proc"
)

const (
	createSuspended            = 0x00000004
	createUnicodeEnvironment   = 0x00000400
	extendedStartupInfoPresent = 0x00080000
	startfUseStdHandles        = 0x00000100

	procThreadAttributePseudoConsole = 0x00020016

	defaultCols, defaultRows = 80, 24
	readChunk                = 32 << 10
	outputQueue              = 16
)

var (
	conptyDLL               = syscall.NewLazyDLL("kernel32.dll")
	procCreatePseudoConsole = conptyDLL.NewProc("CreatePseudoConsole")
	procResizePseudoConsole = conptyDLL.NewProc("ResizePseudoConsole")
	procClosePseudoConsole  = conptyDLL.NewProc("ClosePseudoConsole")
	procInitAttributeList   = conptyDLL.NewProc("InitializeProcThreadAttributeList")
	procUpdateAttribute     = conptyDLL.NewProc("UpdateProcThreadAttribute")
	procDeleteAttributeList = conptyDLL.NewProc("DeleteProcThreadAttributeList")
	procCreateProcessW      = conptyDLL.NewProc("CreateProcessW")
)

// Pty is the tool's pseudo console. The node holds it, so the tool outlives any viewer.
//
// One goroutine drains the output pipe for the life of the console: ClosePseudoConsole can wait
// until the pipe is drained, so a Close must never depend on the caller still reading.
type Pty struct {
	hpc  uintptr
	inW  syscall.Handle
	proc syscall.Handle // the tool's process; the watcher closes it
	job  *proc.Job

	pcMu     sync.RWMutex // guards hpc against use after ClosePseudoConsole
	pcClosed bool
	pcOnce   sync.Once

	wmu     sync.Mutex // guards inW
	inClose bool

	out      chan []byte
	pending  []byte
	quit     chan struct{} // closed by Close: the drain discards what nobody reads
	quitOnce sync.Once
}

// Start runs cmd on a new pseudo console of size, in its own job. It sets cmd.Process; cmd.Start
// and cmd.Wait are not used.
func Start(cmd *exec.Cmd, size Size) (*Pty, error) {
	if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil || len(cmd.ExtraFiles) != 0 {
		return nil, errors.New("a command on a pseudo console takes no stdin, stdout, stderr or extra files")
	}
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	if cmd.Process != nil {
		return nil, errors.New("command already started")
	}
	if err := procCreatePseudoConsole.Find(); err != nil {
		return nil, fmt.Errorf("this Windows has no pseudo console: %w", err)
	}
	if size.Cols == 0 || size.Rows == 0 {
		size = Size{Cols: defaultCols, Rows: defaultRows}
	}
	appName, cmdLine, env, dir, err := processArgs(cmd)
	if err != nil {
		return nil, err
	}

	var inR, inW, outR, outW syscall.Handle
	if err := syscall.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, fmt.Errorf("open the input pipe: %w", err)
	}
	if err := syscall.CreatePipe(&outR, &outW, nil, 0); err != nil {
		closeHandles(inR, inW)
		return nil, fmt.Errorf("open the output pipe: %w", err)
	}
	var hpc uintptr
	if r, _, _ := procCreatePseudoConsole.Call(coord(size), uintptr(inR), uintptr(outW), 0, uintptr(unsafe.Pointer(&hpc))); r != 0 {
		closeHandles(inR, inW, outR, outW)
		return nil, fmt.Errorf("create the pseudo console: HRESULT 0x%08x", uint32(r))
	}
	// The console holds its own ends now.
	closeHandles(inR, outW)

	pi, err := createOnConsole(hpc, appName, cmdLine, env, dir)
	if err != nil {
		closeHandles(outR, inW)
		procClosePseudoConsole.Call(hpc)
		return nil, err
	}
	_ = syscall.CloseHandle(pi.Thread)

	p := &Pty{
		hpc: hpc, inW: inW, proc: pi.Process,
		out: make(chan []byte, outputQueue), quit: make(chan struct{}),
	}
	go p.pump(outR)

	job, err := proc.AdoptSuspended(int(pi.ProcessId))
	if err != nil {
		_ = syscall.TerminateProcess(pi.Process, 1)
		_ = syscall.CloseHandle(pi.Process)
		_ = p.Close()
		return nil, fmt.Errorf("start %s in a job: %w", cmd.Path, err)
	}
	p.job = job
	if cmd.Process, err = os.FindProcess(int(pi.ProcessId)); err != nil {
		_ = job.Terminate()
		_ = job.Close()
		_ = syscall.CloseHandle(pi.Process)
		_ = p.Close()
		return nil, fmt.Errorf("find process %d: %w", pi.ProcessId, err)
	}
	go p.watch()
	return p, nil
}

type startupInfoEx struct {
	syscall.StartupInfo
	attributeList unsafe.Pointer
}

// createOnConsole starts the process suspended on hpc. No handle is inherited. The standard
// handles are set invalid, so the tool takes the console's and never the node's own (its
// err.log).
func createOnConsole(hpc uintptr, appName, cmdLine *uint16, env []uint16, dir *uint16) (syscall.ProcessInformation, error) {
	var pi syscall.ProcessInformation
	var size uintptr
	// The first call only reports the size: it fails with ERROR_INSUFFICIENT_BUFFER.
	procInitAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return pi, errors.New("size the process attribute list: 0 bytes")
	}
	// Words, so the list is aligned for pointers.
	buf := make([]uintptr, (size+unsafe.Sizeof(uintptr(0))-1)/unsafe.Sizeof(uintptr(0)))
	list := unsafe.Pointer(&buf[0])
	if r, _, e := procInitAttributeList.Call(uintptr(list), 1, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return pi, fmt.Errorf("set up the process attribute list: %w", e)
	}
	defer func() {
		procDeleteAttributeList.Call(uintptr(list))
		runtime.KeepAlive(buf)
	}()
	if r, _, e := procUpdateAttribute.Call(uintptr(list), 0, procThreadAttributePseudoConsole, hpc, unsafe.Sizeof(hpc), 0, 0); r == 0 {
		return pi, fmt.Errorf("attach the pseudo console to the process: %w", e)
	}

	invalid := syscall.Handle(^uintptr(0))
	var si startupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = startfUseStdHandles
	si.StdInput, si.StdOutput, si.StdErr = invalid, invalid, invalid
	si.attributeList = list

	var envPtr *uint16
	if len(env) > 0 {
		envPtr = &env[0]
	}
	flags := uintptr(extendedStartupInfoPresent | createUnicodeEnvironment | createSuspended)
	r, _, e := procCreateProcessW.Call(
		uintptr(unsafe.Pointer(appName)), uintptr(unsafe.Pointer(cmdLine)), 0, 0, 0, flags,
		uintptr(unsafe.Pointer(envPtr)), uintptr(unsafe.Pointer(dir)),
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return pi, fmt.Errorf("create process: %w", e)
	}
	return pi, nil
}

// processArgs gives the application, the command line (built as os/exec builds it), the
// environment block and the folder of cmd.
func processArgs(cmd *exec.Cmd) (appName, cmdLine *uint16, env []uint16, dir *uint16, err error) {
	path := cmd.Path
	if cmd.Dir != "" && !filepath.IsAbs(path) && strings.ContainsAny(path, `\/`) {
		// As syscall.StartProcess does: a relative path is relative to the folder of the tool.
		path = filepath.Join(cmd.Dir, path)
	}
	if appName, err = syscall.UTF16PtrFromString(path); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("path of %q: %w", cmd.Path, err)
	}
	args := cmd.Args
	if len(args) == 0 {
		args = []string{cmd.Path}
	}
	var sb strings.Builder
	for i, a := range args {
		if i > 0 {
			sb.WriteByte(' ')
		}
		if i == 0 && !strings.ContainsAny(a, " \t\"") {
			sb.WriteString(a)
			continue
		}
		sb.WriteString(syscall.EscapeArg(a))
	}
	if cmdLine, err = syscall.UTF16PtrFromString(sb.String()); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("command line of %q: %w", cmd.Path, err)
	}
	environ := cmd.Environ()
	// As createEnvBlock does: sorted without regard to case, which CreateProcess expects.
	sort.SliceStable(environ, func(i, j int) bool {
		return strings.ToUpper(envName(environ[i])) < strings.ToUpper(envName(environ[j]))
	})
	for _, kv := range environ {
		if strings.IndexByte(kv, 0) >= 0 {
			return nil, nil, nil, nil, errors.New("an environment entry holds a NUL")
		}
		u, _ := syscall.UTF16FromString(kv)
		env = append(env, u...)
	}
	env = append(env, 0)
	if cmd.Dir != "" {
		if dir, err = syscall.UTF16PtrFromString(cmd.Dir); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("folder %q: %w", cmd.Dir, err)
		}
	}
	return appName, cmdLine, env, dir, nil
}

// envName is the name of an entry; a leading = belongs to the name (a drive's folder).
func envName(kv string) string {
	if i := strings.IndexByte(kv[min(1, len(kv)):], '='); i >= 0 {
		return kv[:i+1]
	}
	return kv
}

func coord(s Size) uintptr { return uintptr(uint32(s.Cols) | uint32(s.Rows)<<16) }

func closeHandles(hs ...syscall.Handle) {
	for _, h := range hs {
		_ = syscall.CloseHandle(h)
	}
}

// pump copies the output pipe to the queue until the console ends it. After Close it keeps
// reading and discards, so ClosePseudoConsole is never left waiting on a full pipe.
func (p *Pty) pump(outR syscall.Handle) {
	defer close(p.out)
	defer syscall.CloseHandle(outR)
	buf := make([]byte, readChunk)
	for {
		var n uint32
		err := syscall.ReadFile(outR, buf, &n, nil)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			select {
			case p.out <- chunk:
			case <-p.quit:
			}
		}
		if err != nil {
			return
		}
	}
}

// watch closes the console when the tool exits, so Read gives the last output and then io.EOF.
func (p *Pty) watch() {
	_, _ = syscall.WaitForSingleObject(p.proc, syscall.INFINITE)
	_ = syscall.CloseHandle(p.proc)
	p.closeConsole()
}

func (p *Pty) closeConsole() {
	p.pcOnce.Do(func() {
		// The lock only sets the flag: ClosePseudoConsole can wait on the drain, and a Resize
		// holding the read lock must never sit behind it.
		p.pcMu.Lock()
		p.pcClosed = true
		p.pcMu.Unlock()
		procClosePseudoConsole.Call(p.hpc)
		// The console is gone, so a Write blocked on a full pipe has failed and released wmu.
		p.wmu.Lock()
		_ = syscall.CloseHandle(p.inW)
		p.inClose = true
		p.wmu.Unlock()
	})
}

func (p *Pty) Read(b []byte) (int, error) {
	if len(p.pending) == 0 {
		select {
		case chunk, ok := <-p.out:
			if !ok {
				return 0, io.EOF
			}
			p.pending = chunk
		case <-p.quit:
			return 0, io.EOF
		}
	}
	n := copy(b, p.pending)
	p.pending = p.pending[n:]
	return n, nil
}

func (p *Pty) Write(b []byte) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.inClose {
		return 0, io.ErrClosedPipe
	}
	var n uint32
	err := syscall.WriteFile(p.inW, b, &n, nil)
	return int(n), err
}

func (p *Pty) Resize(size Size) error {
	p.pcMu.RLock()
	defer p.pcMu.RUnlock()
	if p.pcClosed {
		return io.ErrClosedPipe
	}
	if r, _, _ := procResizePseudoConsole.Call(p.hpc, coord(size)); r != 0 {
		return fmt.Errorf("set pseudo console size %dx%d: HRESULT 0x%08x", size.Cols, size.Rows, uint32(r))
	}
	return nil
}

// Close hangs up the tool: each process on the console gets CTRL_CLOSE_EVENT. It is safe twice
// and under a blocked Read, which returns io.EOF.
func (p *Pty) Close() error {
	p.quitOnce.Do(func() { close(p.quit) })
	p.closeConsole()
	return nil
}

// Job holds the tool and all it starts.
func (p *Pty) Job() *proc.Job { return p.job }

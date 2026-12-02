package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/term"
)

const (
	shellDefaultCols = 80
	shellDefaultRows = 24
	shellMaxSide     = 1000
	// shellDrain is how long output may still arrive after the process has exited: a background
	// process that kept the pty or a pipe open must not hold the caller's exit.
	shellDrain = 2 * time.Second
)

type shellServer struct {
	logger    telemetry.Logger
	container func() bool
}

// shellHandler is the shell method: a process on this node's host, with its bytes on the connection.
// Its authz row is the operator class; the check here repeats it.
func shellHandler(logger telemetry.Logger, container func() bool) serve.BytesHandler {
	return (&shellServer{logger: logger, container: container}).serve
}

func (s *shellServer) serve(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
	c := req.Caller
	if c.Role == protocol.RoleWorker {
		return nil, &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: "only the operator may open a shell on a node",
			Hint:    "run op container shell from your own shell, on the node itself",
		}
	}
	if c.Remote() && (!s.container() || c.Role != protocol.RoleChief || c.Lead || !c.ChiefNode) {
		return nil, &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: "a remote shell opens only on a worker container node, from the chief node",
			Hint:    "run it at that node's own console",
		}
	}
	var p protocol.ShellParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, shellBadParams()
	}
	for _, w := range p.Argv {
		if strings.ContainsRune(w, 0) {
			return nil, shellBadParams()
		}
	}
	size := term.Size{Cols: shellDefaultCols, Rows: shellDefaultRows}
	if p.TTY && p.Cols > 0 && p.Rows > 0 {
		size = clampSize(p.Cols, p.Rows)
	}
	cmd, err := shellCommand(ctx, p)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot find a shell on this host: %v", err)}
	}
	s.logDecision(c, req.Trace, p)
	if p.TTY {
		return s.runPty(ctx, b, cmd, size)
	}
	return s.runPipes(b, cmd)
}

func shellBadParams() *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeBadParams,
		Message: `shell params are {"argv": ["..."], "tty": bool, "cols": int, "rows": int}`,
		Hint:    "see docs/PROTOCOL.md",
	}
}

func clampSize(cols, rows int) term.Size {
	return term.Size{Cols: uint16(min(cols, shellMaxSide)), Rows: uint16(min(rows, shellMaxSide))}
}

// logDecision records that this caller was allowed a shell. Refusals are logged by authz.
func (s *shellServer) logDecision(c protocol.Caller, trace string, p protocol.ShellParams) {
	if s.logger == nil {
		return
	}
	who := fmt.Sprintf("role %s, carrier %s", c.Role, c.Carrier)
	if c.Device != "" {
		who += ", device " + c.Device
	}
	if c.Login != "" {
		who += ", login " + c.Login
	}
	// The argument words stay out of the log: a command line can hold a secret.
	_ = s.logger.Log(telemetry.Entry{
		Time: time.Now(), Level: "info", Op: "authz.decision", Status: "allowed", Trace: trace, Session: c.Session,
		Msg: fmt.Sprintf("method shell, caller %s: allowed (tty %t, %d argument words)", who, p.TTY, len(p.Argv)),
	})
}

// shellCommand builds the process: the argument words as they are, or the login shell of this host.
func shellCommand(ctx context.Context, p protocol.ShellParams) (*exec.Cmd, error) {
	facts, err := serve.Probe(ctx, serve.Request{})
	if err != nil {
		return nil, err
	}
	home := ""
	shell := ""
	if pr, ok := facts.(protocol.ProbeResult); ok {
		home, shell = pr.Home, pr.Shell
	}
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "windows":
		cmd = exec.CommandContext(ctx, "powershell.exe", windowsArgs(p.Argv)...)
	case len(p.Argv) == 0:
		if shell == "" {
			return nil, errors.New("the probe named no shell")
		}
		cmd = exec.CommandContext(ctx, shell, "-l")
	default:
		cmd = exec.CommandContext(ctx, p.Argv[0], p.Argv[1:]...)
	}
	if home != "" {
		if st, err := os.Stat(home); err == nil && st.IsDir() {
			cmd.Dir = home
		}
	}
	cmd.Env = os.Environ()
	if p.TTY && os.Getenv("TERM") == "" {
		cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	}
	cmd.WaitDelay = shellDrain
	return cmd, nil
}

// windowsArgs is PowerShell's command line. The words go in one -EncodedCommand script, each one
// single-quoted, so none is re-split or re-read by a shell; no words open an interactive PowerShell.
func windowsArgs(argv []string) []string {
	if len(argv) == 0 {
		return []string{"-NoLogo"}
	}
	words := make([]string, len(argv))
	for i, w := range argv {
		var b strings.Builder
		b.WriteByte('\'')
		for _, r := range w {
			b.WriteRune(r)
			if strings.ContainsRune("'‘’‚‛", r) {
				b.WriteRune(r)
			}
		}
		b.WriteByte('\'')
		words[i] = b.String()
	}
	script := "$ProgressPreference = 'SilentlyContinue'; & " + strings.Join(words, " ") + "; exit $LASTEXITCODE"
	units := utf16.Encode([]rune(script))
	raw := make([]byte, 0, 2*len(units))
	for _, u := range units {
		raw = append(raw, byte(u), byte(u>>8))
	}
	return []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw)}
}

// exitCode is the process's code, or 128 plus the signal that ended it.
func exitCode(ps *os.ProcessState) int {
	if ps == nil {
		return 1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// finish turns the end of cmd.Wait into the result. A process that did not start is an error; one that
// ran and failed is its exit code.
func finish(cmd *exec.Cmd, waitErr error) (any, error) {
	var ee *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &ee) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("the shell process failed: %v", waitErr)}
	}
	return protocol.ShellEnd{Exit: exitCode(cmd.ProcessState)}, nil
}

type dataWriter struct{ b *serve.Bytes }

func (w dataWriter) Write(p []byte) (int, error) {
	if err := w.b.Data(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

type stderrWriter struct{ b *serve.Bytes }

func (w stderrWriter) Write(p []byte) (int, error) {
	for off := 0; off < len(p); {
		n := min(len(p)-off, protocol.MaxDataBytes/2)
		if err := w.b.Control(protocol.ShellControl{Kind: protocol.ShellControlStderr, Data: p[off : off+n]}); err != nil {
			return 0, err
		}
		off += n
	}
	return len(p), nil
}

// runPipes runs the process with stdin, stdout and stderr apart. The caller's end closes stdin.
func (s *shellServer) runPipes(b *serve.Bytes, cmd *exec.Cmd) (any, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot open stdin: %v", err)}
	}
	cmd.Stdout, cmd.Stderr = dataWriter{b}, stderrWriter{b}
	if err := cmd.Start(); err != nil {
		return nil, startFailed(cmd, err)
	}
	go func() {
		defer stdin.Close()
		for f := range b.Recv() {
			if f.Type == protocol.TypeData {
				if _, err := stdin.Write(f.Data); err != nil {
					return
				}
			}
		}
	}()
	return finish(cmd, cmd.Wait())
}

// runPty runs the process on a pty: stdout and stderr are one stream, resize frames set its size.
func (s *shellServer) runPty(ctx context.Context, b *serve.Bytes, cmd *exec.Cmd, size term.Size) (any, error) {
	pty, err := term.Start(cmd, size)
	if err != nil {
		return nil, startFailed(cmd, err)
	}
	var once sync.Once
	closePty := func() { once.Do(func() { _ = pty.Close() }) }
	defer closePty()

	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, protocol.MaxDataBytes)
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				if b.Data(buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		for f := range b.Recv() {
			switch f.Type {
			case protocol.TypeData:
				if _, err := pty.Write(f.Data); err != nil {
					return
				}
			case protocol.TypeControl:
				var c protocol.ShellControl
				if json.Unmarshal(f.Control, &c) == nil && c.Kind == protocol.ShellControlResize && c.Cols > 0 && c.Rows > 0 {
					_ = pty.Resize(clampSize(c.Cols, c.Rows))
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		closePty()
	}()

	waitErr := cmd.Wait()
	select {
	case <-outDone:
	case <-time.After(shellDrain):
	}
	return finish(cmd, waitErr)
}

func startFailed(cmd *exec.Cmd, err error) *protocol.Error {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: command not found on this host", cmd.Path)}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot start %s: %v", cmd.Path, err)}
}

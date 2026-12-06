package attach

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/term"
)

const (
	detachKey     = 0x1d // ctrl-]
	defaultAttach = session.DefaultAttachTimeout
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "attach",
		Summary: "show a session's terminal UI here; ctrl-] detaches",
		Usage:   "op attach <session> [--timeout <duration>]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Flags:   []base.Flag{{Name: "--timeout", Value: "duration", Summary: "wait this long for a busy session, such as 90s, 5m or 300 (seconds); default 60s"}},
		Handler: attachHandler(deps),
	}
}

func attachHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		link.UseOwnerRelay(deps)
		if c.JSON {
			return base.Result{}, base.Usage("read the state with: op ps --json", "op attach shows a terminal; it has no JSON form")
		}
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		timeout, err := Timeout(c, "op attach "+c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		if err := RequireTerminal("op attach"); err != nil {
			return base.Result{}, err
		}
		return base.Result{}, Session(deps, t, timeout, c.Trace)
	}
}

// Timeout reads --timeout; command is what the hint tells the caller to retype.
func Timeout(c base.Call, command string) (time.Duration, error) {
	v, ok := c.Flags["--timeout"]
	if !ok {
		return defaultAttach, nil
	}
	return base.ParseTimeout(v, command, "5m")
}

func RequireTerminal(command string) error {
	if !term.IsTerminal(os.Stdin) {
		return base.Usage("run it in a terminal; a script uses op send and op wait", "%s needs a terminal", command)
	}
	return nil
}

// Session attaches this terminal to a session and prints how the attach ended.
func Session(deps base.Deps, t link.SessionTarget, timeout time.Duration, trace string) error {
	size, err := term.GetSize(os.Stdin)
	if err != nil {
		return base.Failed("run it in a terminal; a script uses op send and op wait", "%v", err)
	}
	conn, err := link.ConnectHost(context.Background(), deps, t.Host, trace)
	if err != nil {
		return err
	}
	defer conn.Close()

	params := session.AttachParams{
		Name: t.Name, Cols: int(size.Cols), Rows: int(size.Rows),
		Term: os.Getenv("TERM"), TimeoutMS: int(timeout.Milliseconds()),
	}
	res, err := runAttach(conn, t, params)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, closingText(t, res))
	return nil
}

func closingText(t link.SessionTarget, res session.AttachResult) string {
	if res.Terminal {
		switch {
		case res.Reason == "tool_exit" && res.ExitCode != nil:
			return fmt.Sprintf("the tool exited with code %d; %s is %s", *res.ExitCode, t, res.State)
		case res.State == session.StateRunning || res.State == session.NeedsYou:
			return fmt.Sprintf("detached from %s; it keeps running", t)
		case res.State == session.Attached:
			return fmt.Sprintf("detached from %s; it stays attached in another terminal", t)
		}
		return fmt.Sprintf("detached from %s; it is %s", t, res.State)
	}
	switch {
	case res.Reason == "terminal_exit":
		return fmt.Sprintf("the tool exited in the terminal; %s is headless again (%s)", t, res.State)
	case res.State == session.Attached:
		return fmt.Sprintf("detached from %s; it stays attached in another terminal", t)
	}
	return fmt.Sprintf("detached from %s; it is headless again (%s)", t, res.State)
}

func StaysAttached(t link.SessionTarget) *base.Error {
	return base.Failed(psCommand(t.Host), "%s stays attached; run op attach %s to return", t, t)
}

// runAttach holds the terminal in raw mode from the attached control to its return. The one
// deferred restore runs before the caller prints anything.
func runAttach(conn *client.Conn, t link.SessionTarget, params session.AttachParams) (session.AttachResult, error) {
	var res session.AttachResult
	stream, err := conn.OpenBytes(context.Background(), "attach", params)
	if err != nil {
		return res, link.NodeCallError(t.Host, err)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(sigs)
	keys, resized, stopInput := term.AttachInput(os.Stdin)
	defer stopInput()

	var mode *term.Mode
	defer func() {
		if mode != nil {
			_ = term.Restore(os.Stdin, mode)
		}
	}()
	var ended atomic.Bool // this side sent end
	lost := StaysAttached(t)

	for {
		select {
		case f, ok := <-stream.Frames():
			if !ok {
				return res, lost
			}
			switch f.Type {
			case protocol.TypeControl:
				var ctl session.AttachControl
				if json.Unmarshal(f.Control, &ctl) != nil {
					continue
				}
				switch ctl.Kind {
				case "waiting":
					state := string(ctl.State)
					if state == "" {
						state = "busy"
					}
					fmt.Fprintf(os.Stderr, "%s is %s; waiting up to %s for its turn to end\n",
						t, state, waitText(time.Duration(ctl.TimeoutMS)*time.Millisecond))
				case "attached":
					if mode, err = term.MakeRaw(os.Stdin); err != nil {
						_ = stream.End()
						return res, base.Failed("run it in a terminal; a script uses op send and op wait", "%v", err)
					}
					fmt.Fprintf(os.Stderr, "attached to %s; ctrl-] detaches\r\n", t)
					go forwardInput(keys, stream, &ended)
				}
			case protocol.TypeData:
				_, _ = os.Stdout.Write(f.Data)
			case protocol.TypeResponse:
				if err := json.Unmarshal(f.Result, &res); err != nil {
					return res, base.Failed(psCommand(t.Host), "decode the attach result: %v", err)
				}
				return res, nil
			case protocol.TypeError:
				return res, link.NodeCallError(t.Host, f.Error)
			case protocol.TypeEnd:
				if ended.Load() {
					res.State, res.Reason = session.Idle, "detach"
					return res, nil
				}
				return res, lost
			}
		case <-resized:
			if size, err := term.GetSize(os.Stdin); err == nil {
				_ = stream.Control(session.AttachControl{Kind: "resize", Cols: int(size.Cols), Rows: int(size.Rows)})
			}
		case <-sigs:
			_ = stream.End()
			return res, StaysAttached(t)
		}
	}
}

// forwardInput sends the typed bytes to the session until ctrl-], which it turns into detach.
// The key itself never goes on. The terminal is never closed.
func forwardInput(keys io.Reader, stream *client.ByteStream, ended *atomic.Bool) {
	buf := make([]byte, 4096)
	for {
		n, err := keys.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if i := bytes.IndexByte(chunk, detachKey); i >= 0 {
				if i > 0 {
					_ = stream.Data(chunk[:i])
				}
				_ = stream.Control(session.AttachControl{Kind: "detach"})
				return
			}
			if stream.Data(chunk) != nil {
				return
			}
		}
		if err != nil {
			ended.Store(true)
			_ = stream.End()
			return
		}
	}
}

func psCommand(host string) string {
	if host == hosts.Local {
		return "run: op ps"
	}
	return "run: op ps " + host
}

func waitText(d time.Duration) string {
	if d > 0 && d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}

package session

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/term"
)

const defaultTerm = "xterm-256color"

// termProc is the tool's terminal UI on a pty the node holds.
//
// States, by stopReason / exited / done:
//   - running: "" / open / open.
//   - stopping: set / open / open. The first end sets stopReason; Stop signals the process, Finish does not.
//   - reaped, state unwritten: set or "" / closed / open.
//   - ended: set / closed / closed. end writes Exited, then closes done.
//   - released: "" / closed / closed. Release closes done and writes no state and sets no reason.
type termProc struct {
	rec    *Record
	logger telemetry.Logger
	cmd    *exec.Cmd
	pty    *term.Pty
	pgid   int
	views  *Viewers

	mu         sync.Mutex
	stopReason string

	exited   chan struct{} // the process has been reaped
	done     chan struct{} // the final state is on disk, or Release ended it
	doneOnce sync.Once
	exitCode int
}

func (t *termProc) Pty() *term.Pty          { return t.pty }
func (t *termProc) Viewers() *Viewers       { return t.views }
func (t *termProc) Exited() <-chan struct{} { return t.exited }
func (t *termProc) Done() <-chan struct{}   { return t.done }
func (t *termProc) ExitCode() int           { return t.exitCode }

func (t *termProc) Stopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopReason != ""
}

func (t *termProc) Deliver(context.Context, Message) (Receipt, error) { return Receipt{}, ErrAttached }

func (t *termProc) Hold(string) (bool, error) { return false, nil }

func (t *termProc) Release(ctx context.Context) error {
	t.terminate(ctx)
	select {
	case <-t.exited:
		t.doneOnce.Do(func() { close(t.done) })
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *termProc) Stop(ctx context.Context, reason string) error { return t.end(ctx, reason, true) }

// Finish writes the exited state of a tool that ended by itself, with the reason given, and tidies what it left.
// A Stop that has the terminal already decides the end instead; Finish then returns once that state is on disk.
func (t *termProc) Finish(ctx context.Context, reason string) error { return t.end(ctx, reason, false) }

func (t *termProc) end(ctx context.Context, reason string, signal bool) error {
	select {
	case <-t.done:
		return nil // released by a switch back: the session is not this terminal's any more
	default:
	}
	t.mu.Lock()
	first := t.stopReason == ""
	if first {
		t.stopReason = reason
	}
	t.mu.Unlock()
	if !first {
		select {
		case <-t.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if signal {
		t.signalTerm()
	}
	t.terminate(ctx)
	select {
	case <-t.exited:
	case <-ctx.Done():
		return ctx.Err()
	}
	code := t.exitCode
	err := t.rec.Update(Event{Kind: EventState, State: Exited, Reason: reason, ExitCode: &code}, func(s *Status) {
		s.State, s.Reason, s.ExitCode = Exited, reason, &code
	})
	entry := telemetry.Entry{Time: time.Now(), Level: "info", Msg: fmt.Sprintf("session %s %s reason=%s exit_code=%d", t.rec.Name(), Exited, reason, code),
		Op: "session.exit", Status: "ok", Trace: telemetry.NewTrace(), Session: t.rec.Name()}
	if err != nil {
		entry.Level, entry.Status, entry.Error = "error", "error", err.Error()
	}
	_ = t.logger.Log(entry)
	t.doneOnce.Do(func() { close(t.done) })
	return nil
}

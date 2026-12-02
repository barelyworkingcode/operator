//go:build darwin || linux

package session

import (
	"context"
	"os"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	osproc "barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/term"
)

func (r inProcess) StartTerminal(_ context.Context, rec *Record, a adapter.Adapter, spec TerminalSpec, secrets []Secret) (Terminal, error) {
	termName := spec.Term
	if termName == "" {
		termName = defaultTerm
	}
	launch, tokenValue := launchOf(rec, append(os.Environ(), "TERM="+termName), rec.resumable(), secrets, r.logger)
	launch.Terminal = true
	if launch.Conversation == "" && rec.Meta().Conversation != "" && !rec.Meta().ConversationEmpty {
		// A new conversation starts in the terminal; the one the headless harness opened held no turn.
		if err := rec.setConversation(""); err != nil {
			return nil, err
		}
	}
	cmd, tokenR, tokenW, err := commandOf(a, rec, launch)
	if err != nil {
		return nil, err
	}
	pty, err := term.Start(cmd, spec.Size)
	if err != nil {
		closeAll(tokenR, tokenW)
		return nil, err
	}
	feedToken(tokenR, tokenW, tokenValue)

	t := &termProc{
		rec: rec, logger: r.logger, cmd: cmd, pty: pty, pgid: cmd.Process.Pid,
		exited: make(chan struct{}), done: make(chan struct{}),
		views: newViewers(pty, spec.Size, rec, r.logger, spec.Ring),
	}
	if err := r.recordTerminal(rec, cmd.Process.Pid); err != nil {
		_ = osproc.SendGroup(t.pgid, osproc.Kill)
		_ = cmd.Wait()
		pty.Close()
		return nil, err
	}
	t.views.begin()
	go t.reap()
	return t, nil
}

func (t *termProc) reap() {
	_ = t.cmd.Wait()
	t.exitCode = t.cmd.ProcessState.ExitCode()
	close(t.exited)
}

// signalTerm asks the group to end; terminate follows with the hang-up and the kill.
func (t *termProc) signalTerm() { _ = osproc.SendGroup(t.pgid, osproc.Term) }

// terminate hangs up the pty, then kills the group once the grace passes. The master closes under
// a blocked reader through the pty's own Close, which wakes it.
func (t *termProc) terminate(ctx context.Context) {
	_ = t.pty.Close()
	select {
	case <-t.exited:
	default:
		grace := time.NewTimer(stopGrace)
		select {
		case <-t.exited:
		case <-grace.C:
		case <-ctx.Done():
		}
		grace.Stop()
	}
	_ = osproc.SendGroup(t.pgid, osproc.Kill)
	select {
	case <-t.exited:
	case <-ctx.Done():
	}
}

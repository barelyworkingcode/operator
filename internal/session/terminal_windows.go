//go:build windows

package session

import (
	"context"
	"os"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/term"
)

func (r inProcess) StartTerminal(_ context.Context, rec *Record, a adapter.Adapter, spec TerminalSpec, secrets []Secret) (Terminal, error) {
	termName := spec.Term
	if termName == "" {
		termName = defaultTerm
	}
	launch, _ := launchOf(rec, append(os.Environ(), "TERM="+termName), rec.resumable(), secrets, r.logger)
	if launch.TokenFD != 0 {
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: "a secret on descriptor 3 cannot reach a harness on Windows",
			Hint:    "bind it with --secret <name>=env:VAR",
		}
	}
	launch.Terminal = true
	if launch.Conversation == "" && rec.Meta().Conversation != "" && !rec.Meta().ConversationEmpty {
		// A new conversation starts in the terminal; the one the headless harness opened held no turn.
		if err := rec.setConversation(""); err != nil {
			return nil, err
		}
	}
	cmd, _, _, err := commandOf(a, rec, launch)
	if err != nil {
		return nil, err
	}
	pty, err := term.Start(cmd, spec.Size)
	if err != nil {
		return nil, err
	}

	t := &termProc{
		rec: rec, logger: r.logger, cmd: cmd, pty: pty, pgid: cmd.Process.Pid,
		exited: make(chan struct{}), done: make(chan struct{}),
		views: newViewers(pty, spec.Size, rec, r.logger, spec.Ring),
	}
	if err := r.recordTerminal(rec, cmd.Process.Pid); err != nil {
		_ = pty.Job().Terminate()
		_, _ = cmd.Process.Wait()
		_ = pty.Close()
		_ = pty.Job().Close()
		return nil, err
	}
	t.views.begin()
	go t.reap()
	return t, nil
}

func (t *termProc) reap() {
	st, err := t.cmd.Process.Wait()
	if err != nil {
		t.exitCode = -1
	} else {
		t.exitCode = st.ExitCode()
	}
	close(t.exited)
}

// signalTerm does nothing: Windows has no SIGTERM, and terminate hangs up the pseudo console.
func (t *termProc) signalTerm() {}

// terminate closes the pseudo console, which sends each attached process CTRL_CLOSE_EVENT, waits
// stopGrace for the exit, then ends the job whether or not the tool has exited. It returns once
// the job holds no process.
func (t *termProc) terminate(ctx context.Context) {
	job := t.pty.Job()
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
	_ = job.Terminate()
	select {
	case <-job.Empty():
	case <-ctx.Done():
	}
	_ = job.Close()
}

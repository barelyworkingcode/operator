//go:build windows

package session

import (
	"context"
)

func (t *termProc) cleanupStart() {
	_ = t.pty.Job().Terminate()
	_, _ = t.cmd.Process.Wait()
	_ = t.pty.Close()
	_ = t.pty.Job().Close()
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
	waitGrace(ctx, t.exited)
	_ = job.Terminate()
	select {
	case <-job.Empty():
	case <-ctx.Done():
	}
	_ = job.Close()
}

//go:build darwin || linux

package session

import (
	"context"

	osproc "barelyworkingcode/operator/internal/proc"
)

func (t *termProc) cleanupStart() {
	_ = osproc.SendGroup(t.pgid, osproc.Kill)
	_ = t.cmd.Wait()
	t.pty.Close()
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
	waitGrace(ctx, t.exited)
	_ = osproc.SendGroup(t.pgid, osproc.Kill)
	select {
	case <-t.exited:
	case <-ctx.Done():
	}
}

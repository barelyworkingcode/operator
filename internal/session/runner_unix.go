//go:build darwin || linux

package session

import (
	"context"
	"os/exec"

	"barelyworkingcode/operator/internal/adapter"
	osproc "barelyworkingcode/operator/internal/proc"
)

// harnessGroup is the handle a platform keeps for the harness's group; a Unix group is only an id.
type harnessGroup struct{}

func checkPlatformLaunch(adapter.Launch) error { return nil }

func startProcCmd(cmd *exec.Cmd) (harnessGroup, error) {
	osproc.SetGroup(cmd)
	return harnessGroup{}, cmd.Start()
}

func (p *proc) cleanupStart() {
	p.signalGroup(osproc.Kill)
	_ = p.cmd.Wait()
}

// signalGroup reaches the harness and everything it started. The group id stays taken
// while any member lives, so the signal cannot hit an unrelated group.
func (p *proc) signalGroup(sig osproc.Signal) { _ = osproc.SendGroup(p.pgid, sig) }

// endStragglers kills what the harness left behind that still holds stdout open.
func (p *proc) endStragglers() { p.signalGroup(osproc.Kill) }

// closeGroup has nothing to release: a process group holds no handle.
func (p *proc) closeGroup() {}

// terminate sends SIGTERM to the group, then SIGKILL once the grace passes.
func (p *proc) terminate(ctx context.Context) {
	select {
	case <-p.exited:
	default:
		p.signalGroup(osproc.Term)
		waitGrace(ctx, p.exited)
	}
	p.signalGroup(osproc.Kill)
}

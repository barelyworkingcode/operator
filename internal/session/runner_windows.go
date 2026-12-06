//go:build windows

package session

import (
	"context"
	"os/exec"
	"syscall"

	"barelyworkingcode/operator/internal/adapter"
	osproc "barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/protocol"
)

const createNoWindow = 0x08000000

// harnessGroup is the job object that holds the harness and everything it starts.
type harnessGroup = *osproc.Job

func checkPlatformLaunch(launch adapter.Launch) error {
	if launch.TokenFD != 0 {
		return &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: "a secret on descriptor 3 cannot reach a harness on Windows",
			Hint:    "bind it with --secret <name>=env:VAR",
		}
	}
	return nil
}

func startProcCmd(cmd *exec.Cmd) (harnessGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
	return osproc.StartInJob(cmd)
}

func (p *proc) cleanupStart() {
	_ = p.group.Terminate()
	_ = p.cmd.Wait()
	p.group.Close()
}

// endStragglers ends what the harness left behind that still holds stdout open.
func (p *proc) endStragglers() { _ = p.group.Terminate() }

// closeGroup releases the job once the final state is ready; a process still in it ends with it.
func (p *proc) closeGroup() { _ = p.group.Close() }

// terminate closes the harness's stdin, which is the polite end on Windows, waits stopGrace for
// its exit, then ends the job whether or not the harness has exited. It returns once the job
// holds no process.
func (p *proc) terminate(ctx context.Context) {
	_ = p.stdin.Close()
	waitGrace(ctx, p.exited)
	_ = p.group.Terminate()
	select {
	case <-p.group.Empty():
	case <-ctx.Done():
	}
}

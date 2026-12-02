//go:build windows

package session

import (
	"context"
	"os"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	osproc "barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/protocol"
)

const createNoWindow = 0x08000000

// harnessGroup is the job object that holds the harness and everything it starts.
type harnessGroup = *osproc.Job

func (r inProcess) Start(ctx context.Context, rec *Record, a adapter.Adapter, resume bool, secrets []Secret) (Running, error) {
	a = freshAdapter(a)
	launch, _ := launchOf(rec, os.Environ(), resume, secrets, r.logger)
	if launch.TokenFD != 0 {
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: "a secret on descriptor 3 cannot reach a harness on Windows",
			Hint:    "bind it with --secret <name>=env:VAR",
		}
	}
	cmd, _, _, err := commandOf(a, rec, launch)
	if err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}

	stdin, pr, childEnds, err := attachStreams(cmd, rec)
	if err != nil {
		return nil, err
	}
	job, err := osproc.StartInJob(cmd)
	closeAll(childEnds...)
	if err != nil {
		pr.Close()
		return nil, err
	}

	p := &proc{
		rec: rec, a: a, logger: r.logger, cmd: cmd, stdin: stdin, pgid: cmd.Process.Pid, group: job,
		exited: make(chan struct{}), pumpDone: make(chan struct{}), done: make(chan struct{}),
	}
	if err := p.record(); err != nil {
		_ = job.Terminate()
		_ = cmd.Wait()
		job.Close()
		pr.Close()
		return nil, err
	}
	go p.reap()
	go p.pump(pr)
	p.open(launch)
	go p.finish()
	return p, nil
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
	select {
	case <-p.exited:
	default:
		grace := time.NewTimer(stopGrace)
		select {
		case <-p.exited:
		case <-grace.C:
		case <-ctx.Done():
		}
		grace.Stop()
	}
	_ = p.group.Terminate()
	select {
	case <-p.group.Empty():
	case <-ctx.Done():
	}
}

//go:build darwin || linux

package session

import (
	"context"
	"os"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	osproc "barelyworkingcode/operator/internal/proc"
)

// harnessGroup is the handle a platform keeps for the harness's group; a Unix group is only an id.
type harnessGroup struct{}

func (r inProcess) Start(ctx context.Context, rec *Record, a adapter.Adapter, resume bool, secrets []Secret) (Running, error) {
	a = freshAdapter(a)
	launch, tokenValue := launchOf(rec, os.Environ(), resume, secrets, r.logger)
	cmd, tokenR, tokenW, err := commandOf(a, rec, launch)
	if err != nil {
		return nil, err
	}
	osproc.SetGroup(cmd)

	stdin, pr, childEnds, err := attachStreams(cmd, rec)
	if err != nil {
		closeAll(tokenR, tokenW)
		return nil, err
	}
	err = cmd.Start()
	closeAll(childEnds...)
	if err != nil {
		pr.Close()
		closeAll(tokenR, tokenW)
		return nil, err
	}
	feedToken(tokenR, tokenW, tokenValue)

	p := &proc{
		rec: rec, a: a, logger: r.logger, cmd: cmd, stdin: stdin, pgid: cmd.Process.Pid,
		exited: make(chan struct{}), pumpDone: make(chan struct{}), done: make(chan struct{}),
	}
	if err := p.record(); err != nil {
		p.signalGroup(osproc.Kill)
		_ = cmd.Wait()
		pr.Close()
		return nil, err
	}
	go p.reap()
	go p.pump(pr)
	p.open(launch)
	go p.finish()
	return p, nil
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
		grace := time.NewTimer(stopGrace)
		select {
		case <-p.exited:
		case <-grace.C:
		case <-ctx.Done():
		}
		grace.Stop()
	}
	p.signalGroup(osproc.Kill)
}

//go:build darwin || linux

package repair

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/proc"
)

const pollEvery = 50 * time.Millisecond

func platformUnsupported() string { return "" }

// stopNode ends one node pid without the node socket: SIGCONT, SIGQUIT (the Go runtime writes
// every stack to stderr and ends), then SIGTERM, then SIGKILL. Signals go to the pid, never the
// group: the harnesses of sessions stay for the new node to recover.
func stopNode(ctx context.Context, pid int, killWait time.Duration) stopResult {
	if pid <= 1 || pid == os.Getpid() {
		return stopResult{Err: errors.New("refusing to signal this pid")}
	}
	gone := func() bool { return proc.Gone(pid) }
	if gone() {
		return stopResult{Ended: true}
	}
	_ = proc.Send(pid, proc.Cont)
	if err := proc.Send(pid, proc.Quit); err != nil && !errors.Is(err, syscall.ESRCH) {
		return stopResult{Err: err}
	}
	if proc.WaitGone(ctx, quitWait, pollEvery, gone) {
		return stopResult{Ended: true, By: "SIGQUIT"}
	}
	_ = proc.Send(pid, proc.Term)
	if proc.WaitGone(ctx, killWait, pollEvery, gone) {
		return stopResult{Ended: true, By: "SIGTERM"}
	}
	_ = proc.Send(pid, proc.Kill)
	if proc.WaitGone(ctx, killedWait, pollEvery, gone) {
		return stopResult{Ended: true, By: "SIGKILL", TermWait: killWait}
	}
	return stopResult{}
}

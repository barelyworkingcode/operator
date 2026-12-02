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

// processGone reports whether the process has ended. A zombie counts as ended.
func processGone(pid int) bool { return proc.Gone(pid) }

// stopNode ends one node pid without the node socket: SIGCONT, SIGQUIT (the Go runtime writes
// every stack to stderr and ends), then SIGTERM, then SIGKILL. Signals go to the pid, never the
// group: the harnesses of sessions stay for the new node to recover.
func stopNode(ctx context.Context, pid int, killWait time.Duration) stopResult {
	if pid <= 1 || pid == os.Getpid() {
		return stopResult{Err: errors.New("refusing to signal this pid")}
	}
	if processGone(pid) {
		return stopResult{Ended: true}
	}
	_ = proc.Send(pid, proc.Cont)
	if err := proc.Send(pid, proc.Quit); err != nil && !errors.Is(err, syscall.ESRCH) {
		return stopResult{Err: err}
	}
	if waitGone(ctx, pid, quitWait) {
		return stopResult{Ended: true, By: "SIGQUIT"}
	}
	_ = proc.Send(pid, proc.Term)
	if waitGone(ctx, pid, killWait) {
		return stopResult{Ended: true, By: "SIGTERM"}
	}
	_ = proc.Send(pid, proc.Kill)
	if waitGone(ctx, pid, killedWait) {
		return stopResult{Ended: true, By: "SIGKILL", TermWait: killWait}
	}
	return stopResult{}
}

// waitGone polls kill(pid, 0) and the zombie check until the deadline. The pid is not a child, so
// there is no handle to wait on.
func waitGone(ctx context.Context, pid int, d time.Duration) bool {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		if processGone(pid) {
			return true
		}
		select {
		case <-ctx.Done():
			return processGone(pid)
		case <-deadline.C:
			return processGone(pid)
		case <-tick.C:
		}
	}
}

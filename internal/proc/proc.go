// Package proc tells a recorded process from a later one that reuses its pid, and ends a
// process group the node did not start (DESIGN section 5).
package proc

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNoPeerPID is a platform that does not report the pid at the far end of a socket.
	ErrNoPeerPID = errors.New("the platform reports no peer pid")

	// ErrGone is a pid that names no process, or a zombie.
	ErrGone = errors.New("no such process")
)

// Identity is what the operating system reports about one process. Two reads of the same
// process give equal values; a later process that reuses the pid does not.
type Identity struct {
	Start   string // compared for equality only
	Cmdline string // the arguments joined by one space
}

// WaitGone polls gone every step until it returns true, limit elapses, or ctx is cancelled.
func WaitGone(ctx context.Context, limit, step time.Duration, gone func() bool) bool {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(step)
	defer tick.Stop()
	for !gone() {
		select {
		case <-tick.C:
		case <-deadline.C:
			return gone()
		case <-ctx.Done():
			return gone()
		}
	}
	return true
}

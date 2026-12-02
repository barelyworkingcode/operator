//go:build darwin || linux

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	pollEvery = 10 * time.Millisecond
	killWait  = 5 * time.Second
)

// GroupGone is true when no process is left in the group. A group that exists but belongs to
// another user is not gone.
func GroupGone(pgid int) bool {
	return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH)
}

// GroupOf is the process group of pid. A missing pid is ErrGone.
func GroupOf(pid int) (int, error) {
	pgid, err := syscall.Getpgid(pid)
	if errors.Is(err, syscall.ESRCH) {
		return 0, ErrGone
	}
	return pgid, err
}

// OwnGroup is the process group of the calling process.
func OwnGroup() int { return syscall.Getpgrp() }

// EndGroup sends SIGTERM to the group and waits until it is empty for at most grace; then it
// sends SIGKILL and waits at most 5 seconds more. The caller has verified the group. The group
// is polled because its members are not children of this process and give no exit signal.
func EndGroup(ctx context.Context, pgid int, grace time.Duration) error {
	if pgid <= 1 {
		return fmt.Errorf("refuse to signal process group %d", pgid)
	}
	if err := signal(pgid, syscall.SIGTERM); err != nil {
		return err
	}
	if waitGone(ctx, pgid, grace) {
		return nil
	}
	if err := signal(pgid, syscall.SIGKILL); err != nil {
		return err
	}
	if waitGone(ctx, pgid, killWait) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("process group %d is not empty: %w", pgid, err)
	}
	return fmt.Errorf("process group %d is not empty after SIGKILL", pgid)
}

func signal(pgid int, sig syscall.Signal) error {
	err := syscall.Kill(-pgid, sig)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("signal process group %d: %w", pgid, err)
	}
	return nil
}

func waitGone(ctx context.Context, pgid int, limit time.Duration) bool {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for !GroupGone(pgid) {
		select {
		case <-tick.C:
		case <-deadline.C:
			return GroupGone(pgid)
		case <-ctx.Done():
			return GroupGone(pgid)
		}
	}
	return true
}

// Gone reports whether the process has ended. A zombie counts as ended: it has exited and only
// waits for its parent to reap it.
func Gone(pid int) bool {
	err := syscall.Kill(pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return true
	}
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	// Minimal containers have no ps; Linux reports the state in /proc.
	if b, rerr := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); rerr == nil {
		if i := strings.LastIndexByte(string(b), ')'); i >= 0 && i+2 < len(b) {
			return b[i+2] == 'Z' || b[i+2] == 'X'
		}
	}
	out, perr := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return perr == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// Signal names a signal Send delivers.
type Signal int

const (
	Cont Signal = iota
	Quit
	Term
	Kill
)

var signals = map[Signal]syscall.Signal{Cont: syscall.SIGCONT, Quit: syscall.SIGQUIT, Term: syscall.SIGTERM, Kill: syscall.SIGKILL}

// Send delivers sig to the process pid.
func Send(pid int, sig Signal) error { return syscall.Kill(pid, signals[sig]) }

// SendGroup delivers sig to every process in group pgid.
func SendGroup(pgid int, sig Signal) error { return syscall.Kill(-pgid, signals[sig]) }

// SetGroup makes cmd lead a new process group, so its id is the pid of cmd.
func SetGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// KillTree ends the process pid started in its own session and everything it started, or
// pid alone when it leads no group.
func KillTree(pid int) {
	if SendGroup(pid, Kill) != nil {
		_ = Send(pid, Kill)
	}
}

// Reap collects the exit of a child of this process, so a killed child leaves no zombie. It does nothing for any other process.
func Reap(pid int) {
	var ws syscall.WaitStatus
	_, _ = syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
}

// SessionOf reads the session id of /proc/<who>/stat ("self" or a pid); false where there is no /proc.
// After the command name come state, ppid, pgrp, session.
func SessionOf(who string) (int, bool) {
	b, err := os.ReadFile("/proc/" + who + "/stat")
	if err != nil {
		return 0, false
	}
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 4 {
		return 0, false
	}
	sid, err := strconv.Atoi(f[3])
	return sid, err == nil
}

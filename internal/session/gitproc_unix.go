//go:build darwin || linux

package session

import (
	"os/exec"
	"sync/atomic"
	"time"

	osproc "barelyworkingcode/operator/internal/proc"
)

const groupGone = 3 * time.Second

// runGit puts git in its own process group and kills the whole group on cancel, so ssh and other
// children cannot outlive the bound. After a cancel it returns only once the group holds no process.
func runGit(cmd *exec.Cmd) error {
	osproc.SetGroup(cmd)
	var cancelled atomic.Bool
	cmd.Cancel = func() error { cancelled.Store(true); return osproc.SendGroup(cmd.Process.Pid, osproc.Kill) }
	err := cmd.Run()
	if cancelled.Load() && cmd.Process != nil && cmd.ProcessState != nil {
		pgid := cmd.Process.Pid
		_ = osproc.SendGroup(pgid, osproc.Kill)
		for deadline := time.Now().Add(groupGone); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if osproc.GroupGone(pgid) {
				break
			}
		}
	}
	return err
}

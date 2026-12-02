//go:build windows

package session

import (
	"os/exec"
	"sync/atomic"
	"time"

	hostproc "barelyworkingcode/operator/internal/proc"
)

const jobEmptyBound = 5 * time.Second

// runGit starts git in a kill-on-close job. When cmd's context ends, the job is terminated, and
// runGit returns only after the job holds no process, so a hung fetch leaves nothing behind.
func runGit(cmd *exec.Cmd) error {
	var job atomic.Pointer[hostproc.Job]
	cmd.Cancel = func() error {
		if j := job.Load(); j != nil {
			return j.Terminate()
		}
		return cmd.Process.Kill()
	}
	j, err := hostproc.StartInJob(cmd)
	if err != nil {
		return err
	}
	job.Store(j)
	defer j.Close()
	werr := cmd.Wait()
	_ = j.Terminate()
	select {
	case <-j.Empty():
	case <-time.After(jobEmptyBound):
	}
	return werr
}

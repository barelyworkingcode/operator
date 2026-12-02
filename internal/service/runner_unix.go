//go:build darwin || linux

package service

import (
	"os"
	"os/exec"
	"syscall"

	osproc "barelyworkingcode/operator/internal/proc"
)

func leadGroup(cmd *exec.Cmd) { osproc.SetGroup(cmd) }

// killTree sends SIGKILL to the command's whole process group, so a child it started dies too.
func killTree(cmd *exec.Cmd) {
	if osproc.SendGroup(cmd.Process.Pid, osproc.Kill) != nil {
		_ = cmd.Process.Kill()
	}
}

// endGroup kills what is left of the group after its leader ended.
func endGroup(cmd *exec.Cmd) { _ = osproc.SendGroup(cmd.Process.Pid, osproc.Kill) }

func signalOf(ee *exec.ExitError) string {
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		if ws.Signal() == syscall.SIGKILL {
			return "killed"
		}
		return ws.Signal().String()
	}
	return ""
}

// buildEnv is an allowlist: nothing of the node's own environment passes but the four names below.
func buildEnv(j Job, in Entry, outType string) []string {
	j.OutType = outType
	env := []string{"HOME=" + j.workDir(), "TMPDIR=" + j.tmpDir()}
	for _, name := range []string{"PATH", "LANG", "LC_ALL", "TZ"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return append(env, opVars(j, in)...)
}

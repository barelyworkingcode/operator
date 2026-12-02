//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

func processGroup() int { return 0 }

func ignoreTerm(string) {}

func onTerm(func()) {}

// detach starts the sleeper without the console, so it ends with the job and not with the
// pseudo console.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200} // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
}

//go:build darwin || linux

package node

import (
	"os/exec"
	"syscall"
)

// detach puts the child in a new session, so closing the starting terminal does not signal it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// RedirectOutput points stdout and stderr at <state>/node/err.log. A no-op on macOS and Linux:
// the starter already did.
func RedirectOutput(string) error { return nil }

// InJob reports whether this process runs inside a job object. Always false off Windows.
func InJob() bool { return false }

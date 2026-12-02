package node

import (
	"os"
	"runtime"

	"barelyworkingcode/operator/internal/proc"
)

// isContainerMain reports a node that is the main process of a container: pid 1, or on Linux a
// process in pid 1's session. A node that Ensure or a service manager started leads its own session,
// and an orphan of a logout has its own session too, so neither is refused.
func isContainerMain() bool {
	if os.Getpid() == 1 {
		return true
	}
	if runtime.GOOS != "linux" {
		return false
	}
	mine, ok := proc.SessionOf("self")
	init, ok2 := proc.SessionOf("1")
	return ok && ok2 && mine == init
}

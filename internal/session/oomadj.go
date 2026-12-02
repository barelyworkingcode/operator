package session

import (
	"os"
	"strconv"
)

// favourSurvival makes the kernel's OOM killer pick a session before the node. An unprivileged process can only raise the value, so
// the sessions are raised and the node keeps its own. Where there is no /proc the write fails and nothing changes.
func favourSurvival(pid int) {
	_ = os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte("500"), 0o644)
}

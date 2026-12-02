//go:build !windows

package loopnet

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

func alive(pid int) bool {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// A killed node nobody reaped is a zombie: its pid answers signals but it is gone.
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i >= 0 && len(s) > i+2 {
			return s[i+2] != 'Z'
		}
	}
	return pid > 0 && syscall.Kill(pid, 0) != syscall.ESRCH
}

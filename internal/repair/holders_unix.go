//go:build darwin || linux

package repair

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// holders lists the pids that hold path open. Linux scans /proc/*/fd; macOS runs lsof. A process
// the caller cannot inspect is missed.
func holders(path string) []int {
	if runtime.GOOS == "linux" {
		return procHolders(path)
	}
	out, err := exec.Command("lsof", "-t", "--", path).Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}

func procHolders(path string) []int {
	want, err := os.Stat(path)
	if err != nil {
		return nil
	}
	procs, _ := filepath.Glob("/proc/[0-9]*")
	var pids []int
	for _, p := range procs {
		pid, err := strconv.Atoi(filepath.Base(p))
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(filepath.Join(p, "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if st, err := os.Stat(filepath.Join(p, "fd", fd.Name())); err == nil && os.SameFile(want, st) {
				pids = append(pids, pid)
				break
			}
		}
	}
	sort.Ints(pids)
	return pids
}

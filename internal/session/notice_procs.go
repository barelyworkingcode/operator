package session

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// processTable maps each live pid to its parent. A zombie is left out: it runs nothing. It is
// false where the check is off (Windows) or the table cannot be read.
func processTable() (map[int]int, bool) {
	switch runtime.GOOS {
	case "windows":
		return nil, false
	case "linux":
		return procTable()
	}
	return psTable()
}

func procTable() (map[int]int, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	table := map[int]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// The command name is field 2, in parentheses, and may hold spaces: count from the last ")".
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) < 2 || f[0] == "Z" {
			continue
		}
		if ppid, err := strconv.Atoi(f[1]); err == nil {
			table[pid] = ppid
		}
	}
	return table, true
}

func psTable() (map[int]int, bool) {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,stat=").Output()
	if err != nil {
		return nil, false
	}
	table := map[int]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[2], "Z") {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			table[pid] = ppid
		}
	}
	return table, true
}

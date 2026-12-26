package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

// processArgv is the argument vector of pid, nil when it cannot be read. On macOS ps joins the arguments, so
// one that holds a space comes back as several.
func processArgv(pid int) []string {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil || len(b) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	}
	out, err := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(out))
}

// shellWrapper is true for a shell that runs a command string, such as `bash -c "go test"`.
func shellWrapper(argv []string) bool {
	if len(argv) < 2 || !strings.HasPrefix(argv[1], "-") || !strings.Contains(argv[1], "c") {
		return false
	}
	return slices.Contains([]string{"sh", "bash", "zsh", "dash", "fish"}, filepath.Base(argv[0]))
}

func opWait(argv []string) bool {
	return len(argv) > 1 && filepath.Base(argv[0]) == "op" && argv[1] == "wait"
}

// runProc is the process a run is named after.
type runProc struct {
	pid     int
	argv    []string
	wrapper bool
}

// findRun walks the processes under root breadth first, lowest pid first, and gives the first that is not a
// shell wrapper, else the last wrapper. A helper is passed over. An `op wait` is not a run: it is left out with
// all under it and the wrappers that only hold it.
func findRun(table map[int]int, root int, helpers map[int]bool) (runProc, bool) {
	kids := map[int][]int{}
	for pid, ppid := range table {
		kids[ppid] = append(kids[ppid], pid)
	}
	var wrappers []runProc
	holdsWait := map[int]bool{}
	seen := map[int]bool{root: true}
	for level := []int{root}; len(level) > 0; {
		var next []int
		for _, p := range level {
			for _, k := range kids[p] {
				if !seen[k] {
					seen[k] = true
					next = append(next, k)
				}
			}
		}
		slices.Sort(next)
		level = level[:0]
		for _, pid := range next {
			if helpers[pid] {
				level = append(level, pid)
				continue
			}
			argv := processArgv(pid)
			if opWait(argv) {
				for p := table[pid]; p != root && p > 1 && !holdsWait[p]; p = table[p] {
					holdsWait[p] = true
				}
				continue
			}
			if !shellWrapper(argv) {
				return runProc{pid: pid, argv: argv}, true
			}
			wrappers = append(wrappers, runProc{pid: pid, argv: argv, wrapper: true})
			level = append(level, pid)
		}
	}
	for _, w := range slices.Backward(wrappers) {
		if !holdsWait[w.pid] {
			return w, true
		}
	}
	return runProc{}, false
}

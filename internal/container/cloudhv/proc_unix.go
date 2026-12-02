//go:build !windows

package cloudhv

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// newSession detaches the VMM from this process's session and terminal, so it outlives op.
func newSession() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func kill(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }

// procStart is the start time of pid (field 22 of /proc/<pid>/stat), and whether it is a live process:
// a zombie or a dead one is not. The start time tells a VMM from a later process that got its pid.
func procStart(pid int) (string, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", false
	}
	// The command name is in parentheses and may hold spaces: the fields after it are the ones read.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return "", false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 || f[0] == "Z" || f[0] == "X" {
		return "", false
	}
	return f[19], true
}

// writePid records the VMM's pid with its start time and returns the start stamp.
func writePid(path string, pid int) (string, error) {
	start, ok := procStart(pid)
	if !ok {
		return "", fmt.Errorf("the VMM (pid %d) ended as it started", pid)
	}
	return start, os.WriteFile(path, []byte(strconv.Itoa(pid)+" "+start+"\n"), 0o600)
}

// pidMatches reports whether vmm.pid still names pid and its start stamp.
func (r *Runtime) pidMatches(name string, pid int, start string) bool {
	b, err := os.ReadFile(r.file(name, "vmm.pid"))
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	return len(f) == 2 && f[0] == strconv.Itoa(pid) && f[1] == start
}

// vmmPid is the pid of the VM's VMM while that process runs.
func (r *Runtime) vmmPid(name string) (int, bool) {
	b, err := os.ReadFile(r.file(name, "vmm.pid"))
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return 0, false
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil || pid <= 0 {
		return 0, false
	}
	start, ok := procStart(pid)
	return pid, ok && start == f[1]
}

func (r *Runtime) alive(name string) bool {
	_, ok := r.vmmPid(name)
	return ok
}

// residentBytes is the VmRSS of pid, or 0.
func residentBytes(pid int) int64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			if f := strings.Fields(v); len(f) > 0 {
				kb, _ := strconv.ParseInt(f[0], 10, 64)
				return kb << 10
			}
		}
	}
	return 0
}

// lockFile takes an exclusive lock on path, waiting for it; the returned function releases it.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

//go:build linux

package proc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

const bootIDFile = "/proc/sys/kernel/random/boot_id"

// Read uses /proc, so a container without ps works. Start is "<boot id>/<start ticks>": the
// ticks count from boot, so the boot id keeps a reboot from matching.
func Read(pid int) (Identity, error) {
	dir := "/proc/" + strconv.Itoa(pid)
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Identity{}, ErrGone
		}
		return Identity{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	ticks, err := startTicks(string(stat))
	if err != nil {
		return Identity{}, err
	}
	boot, err := os.ReadFile(bootIDFile)
	if err != nil {
		return Identity{}, fmt.Errorf("read %s: %w", bootIDFile, err)
	}
	cmdline, err := os.ReadFile(dir + "/cmdline")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Identity{}, ErrGone
		}
		return Identity{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	return Identity{
		Start:   strings.TrimSpace(string(boot)) + "/" + ticks,
		Cmdline: strings.ReplaceAll(strings.TrimSuffix(string(cmdline), "\x00"), "\x00", " "),
	}, nil
}

// startTicks is field 22 of /proc/<pid>/stat. The command name is field 2, in parentheses, and may
// hold spaces and parentheses, so the fields are counted from the last ")".
func startTicks(stat string) (string, error) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return "", errors.New("cannot parse /proc stat: no command name")
	}
	fields := strings.Fields(stat[i+1:])
	if len(fields) < 20 {
		return "", errors.New("cannot parse /proc stat: too few fields")
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return "", ErrGone
	}
	return fields[19], nil
}

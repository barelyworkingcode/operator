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
	ticks, err := StartTicks(pid)
	if err != nil {
		if errors.Is(err, ErrGone) || strings.HasPrefix(err.Error(), "cannot parse") {
			return Identity{}, err
		}
		return Identity{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	boot, err := os.ReadFile(bootIDFile)
	if err != nil {
		return Identity{}, fmt.Errorf("read %s: %w", bootIDFile, err)
	}
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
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

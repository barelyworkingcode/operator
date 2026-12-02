package node

import (
	"bufio"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// limitMemory keeps the heap under 75% of the host's RAM, so a leak is collected hard before the kernel's OOM killer picks the node.
// An explicit GOMEMLIMIT wins.
func limitMemory() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	if n := memoryLimit(f); n > 0 {
		debug.SetMemoryLimit(n)
	}
}

// memoryLimit is 75% of the MemTotal line of a /proc/meminfo text, 0 when there is none.
func memoryLimit(r io.Reader) int64 {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:")
		if !ok {
			continue
		}
		kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
		if err != nil || kb <= 0 {
			return 0
		}
		return kb * 1024 / 4 * 3
	}
	return 0
}

package docker

import (
	"strconv"
	"strings"
)

// cpuSeconds reads usage_usec from a cgroup v2 cpu.stat; 0 when the file has none.
func cpuSeconds(stat string) float64 {
	for _, line := range strings.Split(stat, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || k != "usage_usec" {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return float64(n) / 1e6
		}
	}
	return 0
}

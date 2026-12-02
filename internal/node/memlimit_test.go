package node

import (
	"strings"
	"testing"
)

func TestMemoryLimitIsThreeQuartersOfMemTotal(t *testing.T) {
	got := memoryLimit(strings.NewReader("MemFree: 5 kB\nMemTotal:       16000000 kB\nMemAvailable: 1 kB\n"))
	if want := int64(16000000) * 1024 / 4 * 3; got != want {
		t.Fatalf("limit %d, want %d", got, want)
	}
}

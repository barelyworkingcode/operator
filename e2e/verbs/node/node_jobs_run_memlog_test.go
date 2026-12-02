package node

// verb: node jobs run
// owns: internal/node/memlog.go

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: 12 h full rate, 10-min thinning, 30 d, 20 MiB cap
func TestNodeJobsRunMemlogOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	path := filepath.Join(n.Home, ".op", "node", "mem.jsonl")
	run := func() {
		t.Helper()
		if r := n.Op(t, "node", "jobs", "run", "memlog"); r.Exit != 0 {
			t.Fatalf("node jobs run memlog: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	read := func() (lines []struct {
		PID     int    `json:"pid"`
		Version string `json:"version"`
		RSS     int    `json:"rss_kb"`
		Mark    string `json:"mark"`
	}, size int) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(append(append([]byte("["), bytes.ReplaceAll(bytes.TrimSpace(b), []byte("\n"), []byte(","))...), ']'), &lines); err != nil {
			t.Fatalf("bad lines: %v", err)
		}
		return lines, len(b)
	}

	run()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("memlog wrote %s while off (stat err %v)", path, err)
	}
	if r := n.Op(t, "node", "set", "mem-log", "on"); r.Exit != 0 {
		t.Fatalf("node set mem-log on: exit %d: %s", r.Exit, r.Stderr)
	}
	run()
	first, _ := read()
	if len(first) != 1 || first[0].PID <= 0 || first[0].Version == "" || first[0].RSS <= 0 {
		t.Fatalf("after one run: %+v, want one line with pid, version and rss_kb", first)
	}

	seed := func(at time.Time, mark string) string {
		return fmt.Sprintf(`{"t":%q,"pid":1,"mark":%q}`+"\n", at.UTC().Format(time.RFC3339), mark)
	}
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	bucket := ago(13 * time.Hour).UTC().Truncate(10 * time.Minute) // the three 13h lines share this bucket
	padLine := seed(ago(time.Hour), "pad")
	// Padding first and past 21 MiB: the oldest-first trim takes it and the seeded lines survive.
	seeded := strings.Repeat(padLine, 21<<20/len(padLine)) + seed(ago(31*24*time.Hour), "d31") +
		seed(bucket, "h13a") + seed(bucket.Add(time.Minute), "h13b") + seed(bucket.Add(2*time.Minute), "h13c") +
		seed(ago(time.Hour), "h1a") + seed(ago(time.Hour), "h1b")
	if err := os.WriteFile(path, []byte(seeded), 0o600); err != nil {
		t.Fatal(err)
	}
	run()

	lines, size := read()
	count := map[string]int{}
	for _, l := range lines {
		count[l.Mark]++
	}
	if count["d31"] != 0 || count["h13a"] != 1 || count["h13b"] != 0 || count["h13c"] != 0 || count["h1a"] != 1 || count["h1b"] != 1 {
		t.Fatalf("after the run: %v, want the 31d line gone, only the oldest 13h line and both 1h lines", count)
	}
	if last := lines[len(lines)-1]; size > 20<<20 || last.PID != first[0].PID || last.RSS <= 0 {
		t.Fatalf("file %d bytes, last line %+v, want <= 20 MiB ending in this node's line (pid %d)", size, last, first[0].PID)
	}
}

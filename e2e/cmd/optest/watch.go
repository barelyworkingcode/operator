package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const testLimit = 2 * time.Minute

var errRunLimit = errors.New("run over 6m0s")

// running holds the top-level tests of one test binary that have started and not finished, from its -test.v lines.
// A paused parallel test does not count as running.
type running struct {
	mu    sync.Mutex
	since map[string]time.Time
}

func newRunning() *running { return &running{since: map[string]time.Time{}} }

func (r *running) line(s string) {
	f := strings.Fields(s)
	if len(f) < 3 || strings.Contains(f[2], "/") {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch f[0] + " " + f[1] {
	case "=== RUN", "=== CONT":
		r.since[f[2]] = time.Now()
	case "=== PAUSE", "--- PASS:", "--- FAIL:", "--- SKIP:":
		delete(r.since, f[2])
	}
}

func (r *running) over(now time.Time, limit time.Duration) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	late := ""
	for n, t := range r.since {
		if now.Sub(t) > limit && (late == "" || n < late) {
			late = n
		}
	}
	return late
}

func (r *running) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for n := range r.since {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// watch kills the binary when one of its tests runs over testLimit, and counts that test as failed. Its node processes
// stay until fixture down sweeps the run root.
func (r *running) watch(ctx context.Context, pkg string, p *os.Process, counts *testCounts, done <-chan struct{}) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			if names := r.names(); len(names) > 0 {
				fmt.Fprintf(os.Stderr, "optest: %v, still running: %s %s\n", context.Cause(ctx), pkg, strings.Join(names, " "))
			}
			return
		case now := <-tick.C:
			if name := r.over(now, testLimit); name != "" {
				fmt.Fprintf(os.Stderr, "optest: %s %s over %s; killed its binary\n", pkg, name, testLimit)
				counts.count("--- FAIL: " + name + " (over " + testLimit.String() + ")")
				_ = p.Kill()
				return
			}
		}
	}
}

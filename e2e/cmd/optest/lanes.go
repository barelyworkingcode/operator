package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// pageLaneMem is the memory one page lane needs: 2.0 GiB (a lane peaks at 0.7 to 1.1 GiB over the first, docs/testing-page.md section 6).
const pageLaneMem = 2 << 30

// pageLanes is how many lanes the parallel page packages run on, and why it is 1 when the wish was more.
func pageLanes(lanes, npar int, netw string, kvm bool, memAvail int64) (k int, reason string) {
	k = max(1, min(lanes, npar))
	if k == 1 {
		return 1, ""
	}
	switch {
	case kvm:
		return 1, "--kvm"
	case netw == "tailscale":
		return 1, "--net tailscale"
	case memAvail < int64(k)*pageLaneMem:
		return 1, fmt.Sprintf("MemAvailable %.1f GiB, below 2.0 GiB per lane", float64(memAvail)/(1<<30))
	}
	return k, ""
}

// memAvailable is the MemAvailable line of /proc/meminfo in bytes, 0 when it cannot be read.
func memAvailable() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "MemAvailable:"); ok {
			kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			if err != nil {
				return 0
			}
			return kb << 10
		}
	}
	return 0
}

// laneEnv is lane i's env (i >= 2): its own folder, HOME and fixture file. More than one lane caps GOMAXPROCS so that the
// lanes together stay inside the worker's pids limit.
func laneEnv(env []string, dir string, i int) []string {
	root := filepath.Join(dir, fmt.Sprintf("t%d", i))
	return append(append([]string{}, env...),
		fmt.Sprintf("HOME=%s", filepath.Join(dir, fmt.Sprintf("home%d", i))),
		"OPTEST_ROOT="+root, "OPTEST_FIXTURE="+filepath.Join(root, "fixture.json"))
}

// runLanes runs phases from one queue on k lanes. Lane 1 (env, its fixture already up) works in the caller's
// goroutine; the other k-1 lanes, numbered first.., each bring up a fixture of their own, take from the queue and bring it down.
func runLanes(ctx context.Context, k, first int, dir string, env []string, fixtureCmd func(ctx context.Context, env []string, args ...string) error, upArgs func(lane int) []string,
	queue []phase, exec1 func(env []string, args []string) error) error {
	work := make(chan []string, len(queue))
	for _, ph := range queue {
		work <- ph.args
	}
	close(work)
	drain := func(env []string) {
		for args := range work {
			_ = exec1(env, args)
		}
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for i := first; i < first+k-1; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			le := laneEnv(env, dir, i)
			fail := func(what string, err error) {
				mu.Lock()
				errs = append(errs, fmt.Errorf("lane %d %s: %w", i, what, err))
				mu.Unlock()
			}
			for _, d := range []string{"t%d", "home%d"} {
				if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf(d, i)), 0o700); err != nil {
					fail("mkdir", err)
					return
				}
			}
			defer func() {
				if err := fixtureCmd(context.Background(), le, "down"); err != nil {
					fail("fixture down", err)
				}
			}()
			if err := fixtureCmd(ctx, le, upArgs(i)...); err != nil {
				fail("fixture up", err)
				return
			}
			drain(le)
		}()
	}
	drain(env)
	wg.Wait()
	return errors.Join(errs...)
}

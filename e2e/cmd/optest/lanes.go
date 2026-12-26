package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// pageLaneMem is the memory one page lane needs: 2.0 GiB (a lane peaks at 0.7 to 1.1 GiB over the first, docs/testing-page.md section 6).
const pageLaneMem = 2 << 30

// cliLaneMem is the memory one concurrent CLI lane needs alongside page lanes: 512 MiB (2 page + 2 CLI need 5.0 GiB).
const cliLaneMem = 512 << 20

// planInPlaceLanes chooses CLI and page lane counts and whether both phases run concurrently.
func planInPlaceLanes(lanes, ncli, npar int, netw string, wire bool, memAvail int64) (cliK, pageK int, parallel bool, reason string) {
	if lanes <= 1 || wire {
		return min(1, ncli), min(1, npar), false, ""
	}
	if ncli == 0 || npar == 0 {
		cliK = min(lanes, ncli)
		if npar > 0 {
			pageK, reason = pageLanes(lanes, npar, netw, memAvail)
		}
		return cliK, pageK, false, reason
	}
	// CLI stays at 2 lanes; a third page lane comes only through lanesFit, which keeps it off a small pids cap.
	cliK = min(lanes, ncli, 2)
	pageK = min(lanes, npar)
	if memAvail >= int64(pageK)*pageLaneMem+int64(cliK)*cliLaneMem {
		return cliK, pageK, true, ""
	}
	cliK = min(lanes, ncli)
	pageK, reason = pageLanes(lanes, npar, netw, memAvail)
	if reason == "" {
		reason = fmt.Sprintf("MemAvailable %.1f GiB, running CLI and page sequentially", float64(memAvail)/(1<<30))
	}
	return cliK, pageK, false, reason
}

// lanesFit is the lane count a run can hold: 3 needs at least 7.0 GiB available (3 page lanes
// beside 2 CLI lanes) and a pids.max cap that is absent, max, or at least 1024, else it runs as
// 2. New Docker workers get a 2048 pids limit to leave room for concurrent forks.
func lanesFit(lanes int, capVal, memAvail int64) int {
	if lanes == 3 && (memAvail < 3*pageLaneMem+2*cliLaneMem || (capVal >= 0 && capVal < 1024)) {
		return 2
	}
	return lanes
}

// pidsMax returns the cgroup's pids.max limit, or -1 where there is none: no file (a VM worker)
// or the value "max". An unreadable value reads as 0, which still holds the third lane off.
func pidsMax() int64 {
	b, err := os.ReadFile("/sys/fs/cgroup/pids.max")
	if err != nil {
		return -1
	}
	s := strings.TrimSpace(string(b))
	if s == "max" {
		return -1
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func cliTier(pkg string) int {
	switch pkgDir(pkg) {
	case "e2e/journeys", "e2e/verbs/host", "e2e/verbs/nodeupgrade":
		return 0
	case "e2e/verbs/node", "e2e/verbs/goal", "e2e/verbs/attach", "e2e/verbs/tool", "e2e/verbs/topic":
		return 1
	default:
		return 2
	}
}

// orderCLI schedules the slowest CLI packages first, then medium verb packages, preserving original order within each tier.
func orderCLI(cli []phase, jobs []job) []phase {
	out := slices.Clone(cli)
	slices.SortStableFunc(out, func(a, b phase) int {
		return cmp.Compare(cliTier(jobs[a.ni].pkg), cliTier(jobs[b.ni].pkg))
	})
	return out
}

// pageLanes is how many lanes the parallel page packages run on, and why it is 1 when the wish was more.
func pageLanes(lanes, npar int, netw string, memAvail int64) (k int, reason string) {
	k = max(1, min(lanes, npar))
	if k == 1 {
		return 1, ""
	}
	switch {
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

// laneEnv is lane i's env (i >= 2): its own folder, HOME, fixture file, and (when peerRun is non-empty) peer prefix.
// More than one lane caps GOMAXPROCS so that the lanes together stay inside the worker's pids limit.
func laneEnv(env []string, dir string, i int, peerRun string) []string {
	root := filepath.Join(dir, fmt.Sprintf("t%d", i))
	out := append(append([]string{}, env...),
		fmt.Sprintf("HOME=%s", filepath.Join(dir, fmt.Sprintf("home%d", i))),
		"OPTEST_ROOT="+root, "OPTEST_FIXTURE="+filepath.Join(root, "fixture.json"))
	if peerRun != "" {
		out = append(out, fmt.Sprintf("OPTEST_PEER_PREFIX=optest-%s-%d-", peerRun, i))
	}
	return out
}

// runLanes runs phases from one queue on k lanes. When useLane1 is true, Lane 1 (env) works in the caller's
// goroutine (after calling lane1Up if non-nil) and the other k-1 lanes, numbered first..first+k-2, each bring up
// a fixture of their own, take from the queue and bring it down. When useLane1 is false, all k lanes numbered
// first..first+k-1 bring up their own fixtures via laneEnv.
func runLanes(ctx context.Context, k, first int, useLane1 bool, lane1Up func() error, dir, peerRun string, env []string, fixtureCmd func(ctx context.Context, env []string, args ...string) error, upArgs func(lane int) []string,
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
	extra := k
	if useLane1 {
		extra = k - 1
	}
	for i := first; i < first+extra; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			le := laneEnv(env, dir, i, peerRun)
			fail := func(what string, err error) {
				mu.Lock()
				errs = append(errs, fmt.Errorf("lane %d %s: %w", i, what, err))
				mu.Unlock()
			}
			for _, d := range []string{"t%d", "home%d"} {
				// A lane number can recur across phases (the tail reuses lanes the page phase used):
				// the dir may already exist, and fixture up writes its state fresh.
				if err := os.MkdirAll(filepath.Join(dir, fmt.Sprintf(d, i)), 0o700); err != nil {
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
	if useLane1 {
		if lane1Up == nil || lane1Up() == nil {
			drain(env)
		}
	}
	wg.Wait()
	return errors.Join(errs...)
}

// splitPage returns each page phase as two phases that together run each of its tests once; a phase whose job has
// a --run pattern comes back unchanged. The second part skips the first part's tests rather than naming its own, so
// a test the name scan misses still runs.
func splitPage(par []phase, jobs []job) []phase {
	var out []phase
	for _, ph := range par {
		pkg := jobs[ph.ni].pkg
		if jobs[ph.ni].re != "" {
			out = append(out, ph)
			continue
		}
		last := lastTests(pkg)
		files, _ := filepath.Glob(filepath.Join(strings.TrimPrefix(pkg, "barelyworkingcode/operator/"), "*_test.go"))
		var names []string
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			for _, m := range testFunc.FindAllStringSubmatch(string(b), -1) {
				if !slices.Contains(last, m[1]) {
					names = append(names, m[1])
				}
			}
		}
		slices.Sort(names)
		var a []string
		for i := 0; i < len(names); i += 2 {
			a = append(a, names[i])
		}
		out = append(out,
			phase{ph.ni, append(slices.Clone(ph.args), "-test.run", "^("+strings.Join(a, "|")+")$")},
			phase{ph.ni, append(slices.Clone(ph.args), "-test.skip", "^("+strings.Join(append(last, a...), "|")+")$")})
	}
	return out
}

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"flag"

	"barelyworkingcode/operator/e2e/place"
)

var fullPackages = []string{"./e2e/verbs/...", "./e2e/journeys/...", "./e2e/channel/...", "./e2e/page/...", "./internal/..."}

// tailnetPackages is the --full set on --net tailscale: op's own tailnet integration points. Every other test runs on loopnet.
var tailnetPackages = []string{"./e2e/wire"}

// fullSet is the package patterns of --full on netw.
func fullSet(netw string) []string {
	if netw == "tailscale" {
		return tailnetPackages
	}
	return fullPackages
}

const boxPath = "PATH=/opt/optest:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// cmdRun builds, brings one box and one fixture up, runs each selected package's test binary in it,
// and always removes the box. It returns 0 only when every test passed.
func cmdRun(args []string) (int, error) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	pkgs := fs.String("pkg", "", "comma-separated packages, such as ./e2e/smoke")
	inPlace := fs.Bool("in-place", false, "run CLI and wire packages inside this op container")
	kvm := fs.Bool("kvm", false, "run on this Linux KVM host, outside a container, only the tests of files built -tags kvm")
	full := fs.Bool("full", false, "packages under e2e/verbs, e2e/journeys, e2e/channel, e2e/page and internal (on --net tailscale: ./e2e/wire)")
	re := fs.String("run", "", "test name regexp")
	pl := fs.String("place", "", "docker|apple")
	netw := fs.String("net", "loop", "loop|tailscale (dev tailnet: ~/.config/op/dev-tailnet in box mode, with TS_DEV_TAILNET as an in-place fallback)")
	cover := fs.Bool("cover", false, "build op instrumented and write its coverage data to ./cover-<run> on the host (see docs/testing/coverage.md)")
	pageFlag := fs.Bool("page", false, "op1 serves the page (hidden override; a run with a page package sets it itself)")
	keep := fs.Bool("keep", false, "leave the box running and print its id (the devices of a tailscale run stay too)")
	lanes := fs.Int("lanes", 2, "in place: CLI and page packages run on this many fixtures at once (1 to 3)")
	fs.Usage = usage
	fs.Parse(args)
	if *inPlace || *kvm {
		return runInPlace(fs, *pkgs, *full, *re, *netw, *inPlace, *kvm, *lanes)
	}
	if *netw != "loop" && *netw != "tailscale" {
		usage()
	}
	n := 0
	for _, on := range []bool{*pkgs != "", *full} {
		if on {
			n++
		}
	}
	if n != 1 {
		usage()
	}
	p, err := pick(*pl)
	if err != nil {
		return 0, err
	}
	var jobs []job
	switch {
	case *full:
		fmt.Println("full run")
		list, err := expandPkgs(fullSet(*netw), true)
		if err != nil {
			return 0, err
		}
		for _, pk := range list {
			jobs = append(jobs, job{pkg: pk})
		}
	default:
		list, err := expandPkgs(strings.Split(*pkgs, ","), false)
		if err != nil {
			return 0, err
		}
		for _, pk := range list {
			jobs = append(jobs, job{pkg: pk, re: *re})
		}
	}
	jobs, err = hostJobs(jobs)
	if err != nil {
		return 1, err
	}
	if len(jobs) == 0 {
		return 0, nil
	}
	runtimeBin := "docker"
	if p.Name() == "apple" {
		runtimeBin = "container"
	}
	if err := checkPage(jobs, runtimeBin); err != nil {
		return 1, err
	}
	needPage := hasPage(jobs)
	needChromium := hasPasskey(jobs)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var dev *devTailnet
	if *netw == "tailscale" {
		if dev, err = guardDevTailnet(ctx); err != nil {
			return 0, err
		}
	}
	run := newRunID()

	bin, err := build(ctx, run, usesNext(jobs), *cover)
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(filepath.Dir(bin))
	tests := filepath.Join(bin, "tests")
	names, err := compileTests(ctx, tests, jobs)
	if err != nil {
		return 0, err
	}
	if _, err := p.EnsureImage(ctx, needPage, needChromium); err != nil {
		return 0, err
	}

	var pass, fail, skip int
	var upS, testsS, phaseLine string
	t := time.Now()
	start := t
	var fnEnd time.Time
	err = place.WithBox(ctx, p, place.Spec{
		RunID:    run,
		Browser:  needPage,
		Chromium: needChromium,
		Labels:   map[string]string{"optest.place": p.Name()},
		Mounts:   []place.Mount{{Host: bin, Box: "/opt/optest", ReadOnly: true}},
		Keep:     *keep,
	}, func(box place.Box) error {
		defer func() { fnEnd = time.Now() }()
		env := []string{boxPath, "OPTEST_FIXTURE=/t/fixture.json", "OP_RUNTIME=docker"}
		if needPage {
			env = append(env, "OPTEST_BROWSER=/opt/pw")
		}
		if *cover {
			// Every op the fixture, the tests and the nodes start inherits the environment, so one variable covers them all.
			env = append(env, "GOCOVERDIR=/cover")
			mk := []string{"/bin/sh", "-c", "mkdir -p /cover && chmod 777 /cover"}
			if code, err := box.Exec(ctx, mk, []string{boxPath}, nil, os.Stdout, os.Stderr); err != nil || code != 0 {
				return fmt.Errorf("make /cover in the box: exit %d: %v", code, err)
			}
			defer collectCover(box, run, env)
		}
		if dev != nil {
			// The OAuth secret goes in on stdin, never in an argument or an environment, and lives in the box only.
			put := []string{"/bin/sh", "-c", "umask 077; mkdir -p /t/wire && cat > /t/wire/secret"}
			if code, err := box.Exec(ctx, put, []string{boxPath}, strings.NewReader(dev.secret), os.Stdout, os.Stderr); err != nil || code != 0 {
				return fmt.Errorf("put the tailnet credential in the box: exit %d: %v", code, err)
			}
		}
		fxArgs := []string{"fixture", "up", "--nodes", "3", "--net", *netw, "--run", run}
		if *pageFlag || needPage {
			fxArgs = append(fxArgs, "--page")
		}
		code, err := box.Exec(ctx, fxArgs, env, nil, os.Stdout, os.Stderr)
		if err != nil {
			return err
		}
		upS = secs(start)
		if code != 0 {
			return fmt.Errorf("fixture up exited %d", code)
		}
		t = time.Now()
		main, last := testPhases(jobs, names, "/opt/optest/tests", fs.Args())
		var counts testCounts
		exec1 := func(a []string) error {
			var code int
			err := execPhase(&counts, func(w io.Writer) error {
				var execErr error
				code, execErr = box.Exec(ctx, a, env, nil, w, os.Stderr)
				return execErr
			})
			if err != nil {
				return err
			}
			if code != 0 {
				counts.bumpFail()
			}
			return nil
		}
		cliIdx, parIdx, serIdx := phases(jobs)
		if needPage {
			phaseLine = fmt.Sprintf("phases cli %d page %d (%d at once) serial %d", len(cliIdx), len(parIdx), boxPageWidth, len(serIdx))
			fmt.Println("optest:", phaseLine)
		}
		settle := func() error {
			if code, err := box.Exec(ctx, []string{"fixture", "settle"}, env, nil, os.Stdout, os.Stderr); err != nil || code != 0 {
				return fmt.Errorf("fixture settle: exit %d: %v", code, err)
			}
			return nil
		}
		if err := runPhases(jobs, boxPageWidth, main, last, exec1, settle); err != nil {
			return err
		}
		pass, fail, skip = counts.pass, counts.fail, counts.skip
		testsS = secs(t)
		return nil
	})
	downS := "n/a"
	if !fnEnd.IsZero() {
		downS = secs(fnEnd)
	}
	if upS == "" {
		upS = "n/a"
	}
	if testsS == "" {
		testsS = "n/a"
	}
	code, ferr := finish(ctx, pass, fail, skip, len(jobs), upS, testsS, downS, phaseLine, err)
	if dev != nil && !*keep {
		left, serr := dev.sweepDevices(run)
		switch {
		case serr != nil:
			return 1, fmt.Errorf("device sweep: %w", serr)
		case left > 0:
			return 1, fmt.Errorf("%d devices of this run are still on the dev tailnet", left)
		}
	}
	return code, ferr
}

// collectCover stops every node with a normal shutdown so its op writes its counters (a daemon writes them only on a normal exit), then copies
// /cover out of the box to ./cover-<run>. It runs before the box is removed.
func collectCover(box place.Box, run string, env []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// op node down needs the operator, so each node is stopped with its own credential; then wait until no daemon is left.
	stop := `for h in /t/*; do c=$h/.optest/credential; [ -f "$c" ] || continue; HOME=$h OP_SESSION= OP_CREDENTIAL=$(cat "$c") op node down >/dev/null 2>&1; done
for i in $(seq 1 100); do grep -la '[-]-foreground' /proc/[0-9]*/cmdline >/dev/null 2>&1 || break; sleep 0.1; done`
	if _, err := box.Exec(ctx, []string{"/bin/sh", "-c", stop}, env, nil, os.Stderr, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "optest: stop nodes:", err)
	}
	dir := "cover-" + run
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "optest: cover:", err)
		return
	}
	tar := exec.Command("tar", "-xf", "-", "-C", dir)
	in, _ := tar.StdinPipe()
	tar.Stderr = os.Stderr
	if err := tar.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "optest: cover:", err)
		return
	}
	_, err := box.Exec(ctx, []string{"tar", "-cf", "-", "-C", "/cover", "."}, env, nil, in, os.Stderr)
	in.Close()
	tar.Wait()
	if err != nil {
		fmt.Fprintln(os.Stderr, "optest: cover copy:", err)
		return
	}
	fmt.Println("optest: coverage data in", dir)
}

// usesNext reports whether a selected package holds the journeys, which need the second build op-next.
func usesNext(jobs []job) bool {
	for _, j := range jobs {
		if strings.Contains(j.pkg, "e2e/journeys") {
			return true
		}
	}
	return false
}

var orderLast = regexp.MustCompile(`(?m)^// order: last\s*$`)
var testFunc = regexp.MustCompile(`(?m)^func (Test\w+)\(`)

// lastTests names the tests of the files in pkg whose header says "// order: last".
func lastTests(pkg string) []string {
	dir := strings.TrimPrefix(pkg, "barelyworkingcode/operator/")
	files, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		head := string(b)
		if i := strings.Index(head, "\nimport"); i >= 0 {
			head = head[:i]
		}
		if !orderLast.MatchString(head) {
			continue
		}
		for _, m := range testFunc.FindAllStringSubmatch(string(b), -1) {
			out = append(out, m[1])
		}
	}
	return out
}

// kvmBuild marks a test file built only with -tags kvm: it needs a KVM host, not a container engine.
var kvmBuild = regexp.MustCompile(`(?m)^//go:build kvm\s*$`)

// kvmTests lists the tests of pkg's files built only with -tags kvm.
func kvmTests(pkg string) []string {
	dir := strings.TrimPrefix(pkg, "barelyworkingcode/operator/")
	files, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	var names []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || !kvmBuild.Match(b) {
			continue
		}
		for _, m := range testFunc.FindAllStringSubmatch(string(b), -1) {
			names = append(names, m[1])
		}
	}
	return names
}

func finish(ctx context.Context, pass, fail, skip, npkg int, up, tests, down, phaseLine string, err error) (int, error) {
	if phaseLine != "" {
		phaseLine = " " + phaseLine
	}
	fmt.Printf("optest: pass %d fail %d skip %d (%d packages) up %s tests %s down %s%s\n", pass, fail, skip, npkg, up, tests, down, phaseLine)
	if err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 130, nil
	}
	if fail > 0 || pass == 0 {
		return 1, nil
	}
	return 0, nil
}

// expandPkgs turns each pattern with "..." into the packages `go list` finds that hold test files.
func expandPkgs(in []string, lenient bool) ([]string, error) {
	var out []string
	for _, p := range in {
		if !strings.Contains(p, "...") {
			out = append(out, p)
			continue
		}
		b, err := exec.Command("go", "list", "-f", `{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}`, p).Output()
		if err != nil {
			return nil, fmt.Errorf("go list %s: %w", p, err)
		}
		n := len(out)
		out = append(out, strings.Fields(string(b))...)
		if len(out) == n && !lenient {
			return nil, fmt.Errorf("%s matches no test package", p)
		}
	}
	return out, nil
}

// job is one package to test: its --run pattern and the build tags of its test binary.
type job struct {
	pkg, re string
	tags    string // build tags of the test binary; "kvm" on a KVM host
}

// hostJobs runs the lint here (it reads the git tree) and returns the rest for the box.
func hostJobs(in []job) ([]job, error) {
	var box []job
	for _, j := range in {
		var c *exec.Cmd
		switch j.pkg {
		case "./e2e/lint":
			c = exec.Command("go", "run", "./e2e/lint")
		default:
			box = append(box, j)
			continue
		}
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		fmt.Println("optest: host:", strings.Join(c.Args, " "))
		if err := c.Run(); err != nil {
			return nil, fmt.Errorf("%s: %w", strings.Join(c.Args, " "), err)
		}
	}
	return box, nil
}

func compileTests(ctx context.Context, tests string, jobs []job) ([]string, error) {
	if err := os.MkdirAll(tests, 0o755); err != nil {
		return nil, err
	}
	names := make([]string, len(jobs))
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := make(chan int, len(jobs))
	for i := range jobs {
		work <- i
	}
	close(work)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	for range min(len(jobs), 6) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				if pctx.Err() != nil {
					return
				}
				j := jobs[i]
				pkg := j.pkg
				name := fmt.Sprintf("%d.test", i)
				args := []string{"test", "-c", "-o", filepath.Join(tests, name)}
				if j.tags != "" {
					args = append(args, "-tags", j.tags)
				}
				c := exec.CommandContext(pctx, "go", append(args, pkg)...)
				c.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
				c.Stdout, c.Stderr = os.Stderr, os.Stderr
				if err := c.Run(); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("go test -c %s: %w", pkg, err)
						cancel()
					}
					mu.Unlock()
					return
				}
				if _, err := os.Stat(filepath.Join(tests, name)); err != nil {
					fmt.Printf("optest: %s has no test files, skipped\n", pkg)
					name = ""
				}
				names[i] = name
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return names, nil
}

type phase struct {
	ni   int
	args []string
}

// A test file headed "// order: last" runs after every package's other tests, alone.
func testPhases(jobs []job, names []string, tests string, extra []string) (main, last []phase) {
	for ni, name := range names {
		if name == "" {
			continue
		}
		base := []string{filepath.Join(tests, name), "-test.v"}
		lt := lastTests(jobs[ni].pkg)
		a := append([]string{}, base...)
		if jobs[ni].re != "" {
			a = append(a, "-test.run", jobs[ni].re)
		}
		if len(lt) > 0 {
			a = append(a, "-test.skip", "^("+strings.Join(lt, "|")+")$")
		}
		main = append(main, phase{ni, append(a, extra...)})
		var keep []string
		for _, n := range lt {
			if ok, _ := regexp.MatchString(jobs[ni].re, n); jobs[ni].re == "" || ok {
				keep = append(keep, n)
			}
		}
		if len(keep) > 0 {
			last = append(last, phase{ni, append(append([]string{}, base...), append([]string{"-test.run", "^(" + strings.Join(keep, "|") + ")$"}, extra...)...)})
		}
	}
	return main, last
}

func scanTests(r io.Reader, line func(string)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line(sc.Text())
	}
	return sc.Err()
}

type testCounts struct {
	mu               sync.Mutex
	pass, fail, skip int
}

func (c *testCounts) count(line string) {
	c.mu.Lock()
	countTest(line, &c.pass, &c.fail, &c.skip)
	c.mu.Unlock()
}

func (c *testCounts) bumpFail() {
	c.mu.Lock()
	if c.fail == 0 {
		c.fail++ // the binary failed without a failing test: a panic or a build of no tests
	}
	c.mu.Unlock()
}

// execPhase streams stdout from run through scanTests, updating counts, and returns any error
// from run or the scanner.
func execPhase(counts *testCounts, run func(stdout io.Writer) error) error {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer pr.Close()
		done <- scanTests(pr, counts.count)
	}()
	runErr := run(pw)
	_ = pw.Close()
	return errors.Join(runErr, <-done)
}

func countTest(line string, pass, fail, skip *int) {
	fmt.Println(line)
	switch {
	case strings.HasPrefix(line, "--- PASS"):
		*pass++
	case strings.HasPrefix(line, "--- FAIL"):
		*fail++
	case strings.HasPrefix(line, "--- SKIP"):
		*skip++
	}
}

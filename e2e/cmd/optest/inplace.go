package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func runInPlace(fs *flag.FlagSet, pkgs string, full bool, re, netw string, inPlace, kvm bool, lanes int) (int, error) {
	if lanes < 1 || lanes > 3 {
		return 2, errors.New("--lanes takes 1 to 3")
	}
	if inPlace && os.Getenv("OP_CONTAINER") != "1" {
		return 2, errors.New("--in-place runs only inside an op container (OP_CONTAINER=1 is not set)")
	}
	if kvm {
		if full {
			return 2, errors.New("--kvm runs named packages: pass --pkg, not --full")
		}
		if err := kvmHost(); err != nil {
			return 2, err
		}
	}
	if netw != "loop" && netw != "tailscale" {
		return 2, fmt.Errorf("--in-place cannot run with --net %s", netw)
	}
	var unsupported string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "place", "keep", "cover":
			if unsupported == "" {
				unsupported = f.Name
			}
		}
	})
	if unsupported != "" {
		return 2, fmt.Errorf("--in-place cannot run with --%s", unsupported)
	}
	if full == (pkgs != "") {
		return 2, errors.New("--in-place requires --full or --pkg <list>")
	}

	memAvail := memAvailable()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var dev *devTailnet
	if netw == "tailscale" {
		var err error
		dev, err = guardDevTailnet(ctx, os.Getenv("TS_DEV_TAILNET"))
		if err != nil {
			return 2, err
		}
	}

	patterns := strings.Split(pkgs, ",")
	if full {
		fmt.Println("full run")
		patterns = fullSet(netw)
	}
	list, err := expandPkgs(patterns, full)
	if err != nil {
		return 1, err
	}
	skipLine := ""
	if full {
		if changed, err := changedFiles(); err == nil {
			if appsOnly(changed) {
				fmt.Println("skipped every package: only apps/ in the diff against origin/main")
				return 0, nil
			}
			if !pageRule(changed) {
				var kept []string
				for _, pkg := range list {
					if !isPagePkg(pkg) {
						kept = append(kept, pkg)
					}
				}
				skipLine = fmt.Sprintf("skipped e2e/page/... (%d packages): no page path in the diff against origin/main", len(list)-len(kept))
				list = kept
			}
		}
	}
	var jobs []job
	for _, pkg := range list {
		if kvm {
			// Only the kvm tests run on the bare host: every other test of the package stays in its container.
			var names []string
			for _, name := range kvmTests(pkg) {
				if ok, _ := regexp.MatchString(re, name); re == "" || ok {
					names = append(names, name)
				}
			}
			if len(names) == 0 {
				return 2, fmt.Errorf("--kvm: %s has no test built for kvm that --run selects", pkg)
			}
			jobs = append(jobs, job{pkg: pkg, re: "^(" + strings.Join(names, "|") + ")$", tags: "kvm"})
			continue
		}
		jobs = append(jobs, job{pkg: pkg, re: re})
	}

	browser := ""
	if hasPage(jobs) {
		if w := pwVersionWarning(pwCore(pwRoot)); w != "" {
			fmt.Fprintln(os.Stderr, w)
		}
		if browser, err = inPlaceBrowser(hasPasskey(jobs)); err != nil {
			return 2, err
		}
	}

	tmp := os.Getenv("OPTEST_TMP")
	if tmp == "" {
		tmp = os.TempDir()
	}
	tmp, err = fx.SafeRoot(tmp)
	if err != nil {
		return 2, err
	}
	dir, err := os.MkdirTemp(tmp, "optest-")
	if err != nil {
		return 1, err
	}
	run := strings.TrimPrefix(filepath.Base(dir), "optest-")
	if dev != nil {
		// Use the box runner's short hex run ID format in tailnet device names.
		run = newRunID()
	}
	code, err := runInPlaceDir(ctx, dir, run, netw, browser, dev, jobs, fs.Args(), kvm, skipLine, lanes, memAvail)
	if !full || code != 0 || err != nil {
		return code, err
	}
	if netw == "tailscale" {
		fmt.Println("optest: real-engine pass skipped: --net tailscale runs the tailnet set only")
		return code, nil
	}
	if reason := canRunRealPass(ctx); reason != "" {
		fmt.Printf("optest: real-engine pass skipped: %s\n", reason)
		return code, nil
	}
	names := kvmTests("./e2e/verbs/host")
	if len(names) == 0 {
		fmt.Println("optest: real-engine pass skipped: no kvm tests in ./e2e/verbs/host")
		return code, nil
	}
	realDir, err := os.MkdirTemp(tmp, "optest-real-")
	if err != nil {
		return 1, err
	}
	realRun := strings.TrimPrefix(filepath.Base(realDir), "optest-")
	if dev != nil {
		realRun = newRunID()
	}
	realJobs := []job{{pkg: "./e2e/verbs/host", re: "^(" + strings.Join(names, "|") + ")$", tags: "kvm"}}
	return runInPlaceDir(ctx, realDir, realRun, netw, "", dev, realJobs, fs.Args(), true, "", 1, memAvail)
}

func runInPlaceDir(ctx context.Context, dir, run, netw, browser string, dev *devTailnet, jobs []job, extra []string, kvm bool, skipLine string, lanes int, memAvail int64) (code int, err error) {
	defer func() {
		if kvm {
			// Rootless buildah left files owned by the account's subuids in the nodes' storage: only its user
			// namespace may remove them.
			if _, lerr := exec.LookPath("buildah"); lerr == nil {
				if out, uerr := exec.Command("buildah", "unshare", "rm", "-rf", dir).CombinedOutput(); uerr != nil {
					fmt.Fprintf(os.Stderr, "optest: buildah unshare rm -rf %s: %v: %s\n", dir, uerr, strings.TrimSpace(string(out)))
				}
			}
		}
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			code, err = 1, errors.Join(err, removeErr)
		}
	}()
	fmt.Println("in place:", dir)
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, err
	}
	record := filepath.Join(home, ".op", "node", "node.json")
	// The canary guards the account's own node. A KVM host may have none, and then there is nothing to guard.
	guard := true
	if _, err := os.Stat(record); os.IsNotExist(err) {
		if !kvm {
			return 2, errors.New("--in-place needs the container's own op node")
		}
		guard = false
	}
	var before canary
	if guard {
		if before, err = readCanary(record); err != nil {
			return 1, fmt.Errorf("canary: %w", err)
		}
	}

	root, bin, privateHome := filepath.Join(dir, "t"), filepath.Join(dir, "bin"), filepath.Join(dir, "home")
	for _, path := range []string{root, privateHome} {
		if err := os.Mkdir(path, 0o700); err != nil {
			return 1, err
		}
	}
	env := []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + privateHome, "OPTEST_ROOT=" + root, "OPTEST_BIN=" + bin,
		"OPTEST_FIXTURE=" + filepath.Join(root, "fixture.json"),
		"OP_TEST_INPLACE=1",
	}
	if !kvm {
		env = append(env, "OP_RUNTIME=docker")
	}
	if browser != "" {
		env = append(env, "OPTEST_BROWSER="+pwCore(pwRoot), "PLAYWRIGHT_BROWSERS_PATH="+browser)
		env = append(env, browserThreadEnv...)
	}
	for _, key := range []string{"TMPDIR", "TZ", "LANG", "LC_ALL", "TERM", "USER", "OPTEST_SHOTS"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}

	scoped := netw == "tailscale" && !kvm && !hasWire(jobs) && lanes > 1
	if err := buildInto(ctx, bin, usesNext(jobs), false, kvm, scoped); err != nil {
		return 1, err
	}
	var testsJobs []job
	for _, j := range jobs {
		if pkgDir(j.pkg) != "e2e/lint" {
			testsJobs = append(testsJobs, j)
			continue
		}
		lint := filepath.Join(bin, "lint")
		c := exec.CommandContext(ctx, "go", "build", "-o", lint, "./e2e/lint")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return 1, err
		}
		c = exec.CommandContext(ctx, lint)
		c.Env, c.Stdout, c.Stderr = env, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return 1, err
		}
	}
	tests := filepath.Join(bin, "tests")
	names, err := compileTests(ctx, tests, testsJobs)
	if err != nil {
		return 1, err
	}

	if dev != nil {
		bindings, secretDir, secretErr := inPlaceWireSecret(run, dev.secret, os.Getenv("TS_DEV_CHIEF_KEY"))
		if secretDir != "" {
			defer func() {
				if removeErr := os.RemoveAll(secretDir); removeErr != nil {
					code, err = 1, errors.Join(err, removeErr)
				}
			}()
		}
		if secretErr != nil {
			return 1, secretErr
		}
		env = append(env, bindings...)
	}

	fixture := filepath.Join(bin, "fixture")
	fixtureCmdIn := func(ctx context.Context, env []string, args ...string) error {
		c := exec.CommandContext(ctx, fixture, args...)
		c.Env, c.Stdout, c.Stderr = env, os.Stdout, os.Stderr
		return c.Run()
	}
	main, last := testPhases(testsJobs, names, tests, extra)
	var cli, par, serialOnly []phase
	for _, ph := range main {
		pkg := testsJobs[ph.ni].pkg
		switch {
		case !isPagePkg(pkg):
			cli = append(cli, ph)
		case isSerialPkg(pkg):
			serialOnly = append(serialOnly, ph)
		default:
			par = append(par, ph)
		}
	}
	cli = orderCLI(cli, testsJobs)
	cliK, pageK, parallel, reason := planInPlaceLanes(lanes, len(cli), len(par), netw, kvm, hasWire(testsJobs), memAvail)
	if cliK > 1 || parallel {
		env = append(env, "GOMAXPROCS=4")
	}
	peerRun := ""
	if scoped {
		peerRun = run
		env = append(env, fmt.Sprintf("OPTEST_PEER_PREFIX=optest-%s-1-", run))
	}
	fixtureCmd := func(ctx context.Context, args ...string) error { return fixtureCmdIn(ctx, env, args...) }
	upArgs := func(lane int) []string {
		id := run
		if scoped || lane > 1 {
			id = fmt.Sprintf("%s-%d", run, lane)
		}
		return []string{"up", "--nodes", "3", "--net", netw, "--run", id}
	}
	laneUp := upArgs(1)
	if hasPage(jobs) {
		laneUp = append(laneUp, "--page")
	}
	pageUp := func(lane int) []string { return append(upArgs(lane), "--page") }

	// A test binary runs in its package's folder, as under go test: a test may name files relative to it.
	pkgDirs := map[string]string{}
	for i, name := range names {
		if name != "" {
			pkgDirs[filepath.Join(tests, name)] = pkgDir(testsJobs[i].pkg)
		}
	}
	var counts testCounts
	exec1 := func(env []string, args []string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := execPhase(&counts, func(w io.Writer) error {
			c := exec.CommandContext(ctx, args[0], args[1:]...)
			c.Dir, c.Env, c.Stderr, c.Stdout = pkgDirs[args[0]], env, os.Stderr, w
			c.WaitDelay = 2 * time.Second
			return c.Run()
		})
		if err != nil {
			counts.bumpFail()
			fmt.Fprintln(os.Stderr, "optest:", err)
		}
		return nil
	}

	if hasPage(testsJobs) {
		cliIdx, parIdx, serIdx := phases(testsJobs)
		fmt.Printf("optest: phases cli %d page %d (%d at once) serial %d\n", len(cliIdx), len(parIdx), pageK, len(serIdx))
	}
	var (
		upErr   error
		up      string
		laneErr error
		start   time.Time
	)
	if parallel {
		start = time.Now()
		var (
			wg             sync.WaitGroup
			cliErr, pagErr error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			cliErr = runLanes(ctx, cliK, pageK+1, false, nil, dir, peerRun, env, fixtureCmdIn, upArgs, cli, exec1)
			fmt.Printf("optest: cli %d packages, lanes %d, %s\n", len(cli), cliK, secs(t0))
		}()
		go func() {
			defer wg.Done()
			t0 := time.Now()
			bootLane1 := func() error {
				u0 := time.Now()
				upErr = fixtureCmd(ctx, laneUp...)
				up = secs(u0)
				return upErr
			}
			pagErr = runLanes(ctx, pageK, 2, true, bootLane1, dir, peerRun, env, fixtureCmdIn, pageUp, par, exec1)
			fmt.Printf("optest: page %d packages, lanes %d, %s\n", len(par), pageK, secs(t0))
		}()
		wg.Wait()
		laneErr = errors.Join(cliErr, pagErr)
		if upErr == nil {
			exec1Lane1 := func(args []string) error { return exec1(env, args) }
			if phaseErr := runPhases(testsJobs, 1, serialOnly, last, exec1Lane1, func() error { return nil }); phaseErr != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "optest:", phaseErr)
			}
		}
	} else {
		start = time.Now()
		upErr = fixtureCmd(ctx, laneUp...)
		up = secs(start)
		start = time.Now()
		if upErr == nil {
			if len(cli) > 0 {
				t0 := time.Now()
				laneErr = runLanes(ctx, cliK, 2, true, nil, dir, peerRun, env, fixtureCmdIn, upArgs, cli, exec1)
				fmt.Printf("optest: cli %d packages, lanes %d, %s\n", len(cli), cliK, secs(t0))
			}
			var phaseErr error
			if len(cli) > 0 && hasPage(testsJobs) {
				// The page phase starts on op1-op3 alone: the Status pane counts every node and session of the mesh.
				phaseErr = fixtureCmd(ctx, "settle")
			}
			if reason != "" {
				if pageK == 1 {
					fmt.Printf("optest: page lanes 1: %s\n", reason)
				} else {
					fmt.Printf("optest: %s\n", reason)
				}
			}
			if phaseErr == nil && len(par) > 0 {
				t0 := time.Now()
				laneErr = errors.Join(laneErr, runLanes(ctx, pageK, max(cliK, 1)+1, true, nil, dir, peerRun, env, fixtureCmdIn, pageUp, par, exec1))
				fmt.Printf("optest: page %d packages, lanes %d, %s\n", len(par), pageK, secs(t0))
			}
			exec1Lane1 := func(args []string) error { return exec1(env, args) }
			if phaseErr == nil {
				phaseErr = runPhases(testsJobs, 1, serialOnly, last, exec1Lane1, func() error { return nil })
			}
			if phaseErr != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "optest:", phaseErr)
			}
		}
	}
	testsTime := secs(start)
	start = time.Now()
	down := fixtureCmd(context.Background(), "down")
	if dev != nil {
		left, sweepErr := dev.sweepDevices(run)
		if sweepErr != nil {
			down = errors.Join(down, fmt.Errorf("sweep dev tailnet devices: %w", sweepErr))
		} else if left > 0 {
			down = errors.Join(down, fmt.Errorf("%d devices left on the dev tailnet", left))
		}
	}
	if guard {
		after, err := readCanary(record)
		if err != nil {
			return 1, fmt.Errorf("canary: own node changed: %w", err)
		}
		switch {
		case before.pid != after.pid:
			return 1, errors.New("canary: own node changed: pid")
		case before.socket != after.socket || !os.SameFile(before.info, after.info):
			return 1, errors.New("canary: own node changed: socket")
		case !slices.Equal(before.sessions, after.sessions):
			return 1, errors.New("canary: own node changed: sessions")
		}
		fmt.Printf("canary: own node unchanged (pid %d, sessions %d)\n", after.pid, len(after.sessions))
	}
	if down != nil {
		return 1, fmt.Errorf("fixture down: %w", down)
	}
	if upErr != nil && ctx.Err() == nil {
		return 1, fmt.Errorf("fixture up: %w", upErr)
	}
	if laneErr != nil && ctx.Err() == nil {
		return 1, laneErr
	}
	return finish(ctx, counts.pass, counts.fail, counts.skip, len(testsJobs), up, testsTime, secs(start), skipLine, nil)
}

func inPlaceWireSecret(run, secret, chiefSecret string) (bindings []string, dir string, err error) {
	path := filepath.Join("/dev/shm", "optest-"+run)
	if err := os.Mkdir(path, 0o700); err == nil {
		dir = path
		var fs syscall.Statfs_t
		if err := syscall.Statfs(dir, &fs); err == nil && fs.Type == 0x01021994 {
			file := filepath.Join(dir, "wire-secret")
			if err := os.WriteFile(file, []byte(secret), 0o600); err != nil {
				return nil, dir, err
			}
			bindings = []string{"OPTEST_WIRE_SECRET_FILE=" + file}
			if chiefSecret != "" {
				cfile := filepath.Join(dir, "wire-chief-secret")
				if err := os.WriteFile(cfile, []byte(chiefSecret), 0o600); err != nil {
					return nil, dir, err
				}
				bindings = append(bindings, "OPTEST_WIRE_CHIEF_SECRET_FILE="+cfile)
			}
			return bindings, dir, nil
		}
		if err := os.Remove(dir); err != nil {
			return nil, dir, err
		}
		dir = ""
	} else if os.IsExist(err) {
		return nil, "", err
	}
	fmt.Fprintln(os.Stderr, "optest: no tmpfs for the dev tailnet secret; passing it in the environment")
	bindings = []string{"OPTEST_WIRE_SECRET=" + secret}
	if chiefSecret != "" {
		bindings = append(bindings, "OPTEST_WIRE_CHIEF_SECRET="+chiefSecret)
	}
	return bindings, dir, nil
}

type canary struct {
	pid      int
	socket   string
	info     os.FileInfo
	sessions []string
}

func readCanary(record string) (canary, error) {
	var state struct {
		PID    int
		Socket string
	}
	b, err := os.ReadFile(record)
	if err != nil {
		return canary{}, fmt.Errorf("node.json: %w", err)
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return canary{}, fmt.Errorf("node.json: %w", err)
	}
	info, err := os.Stat(state.Socket)
	if err != nil {
		return canary{}, fmt.Errorf("socket: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err = exec.CommandContext(ctx, "op", "ps", "local", "--json").Output()
	if err != nil {
		return canary{}, fmt.Errorf("sessions: op ps local: %w", err)
	}
	var ps struct {
		Sessions []struct{ Name string }
	}
	if err := json.Unmarshal(b, &ps); err != nil {
		return canary{}, fmt.Errorf("sessions: %w", err)
	}
	c := canary{pid: state.PID, socket: state.Socket, info: info}
	for _, session := range ps.Sessions {
		c.sessions = append(c.sessions, session.Name)
	}
	slices.Sort(c.sessions)
	return c, nil
}

// pwRoot is where playwright-core lives; OPTEST_PW_ROOT selects another install. The suite is verified with playwrightWant: WebKit of
// playwright-core 1.65.1 sends no cookie with the manifest request, which fails TestPageLoads with a 401 on /static/manifest.webmanifest.
var pwRoot = cmp.Or(os.Getenv("OPTEST_PW_ROOT"), "/opt/pw")
var pwCLI = pwRoot + "/cli.js"

const playwrightWant = "1.64.1"

// pwVersionWarning is a line to print when the playwright-core under core is not the version the page suite is pinned to, else "".
func pwVersionWarning(core string) string {
	b, err := os.ReadFile(filepath.Join(core, "package.json"))
	if err != nil {
		return ""
	}
	var p struct{ Version string }
	if json.Unmarshal(b, &p) != nil || p.Version == "" || p.Version == playwrightWant {
		return ""
	}
	return fmt.Sprintf("optest: warning: playwright-core %s in %s, the page suite is pinned to %s (Browser.Containerfile); page tests may fail on the newer WebKit", p.Version, core, playwrightWant)
}

// pwCore returns the folder the page driver requires playwright-core from: root itself when the tarball was extracted there,
// else root/node_modules/playwright-core when an npm install put it there (the template recipe).
func pwCore(root string) string {
	if _, err := os.Stat(filepath.Join(root, "index.js")); err != nil {
		nm := filepath.Join(root, "node_modules", "playwright-core")
		if _, err := os.Stat(filepath.Join(nm, "index.js")); err == nil {
			return nm
		}
	}
	return root
}

// inPlaceBrowser returns the folder the page tests find their browsers in, or says how to install them. It looks at the file system only.
func inPlaceBrowser(chromium bool) (string, error) {
	path := os.Getenv("PLAYWRIGHT_BROWSERS_PATH")
	if path == "" {
		path = "/opt/pw-browsers"
	}
	need := []struct{ kind, glob string }{{"WebKit", "webkit-*"}}
	if chromium {
		need = append(need, struct{ kind, glob string }{"Chromium", "chromium_headless_shell-*"})
	}
	if _, err := os.Stat(pwCLI); err != nil {
		return "", fmt.Errorf("page tests need %s: %s not found", need[0].kind, pwCLI)
	}
	for _, n := range need {
		if m, _ := filepath.Glob(filepath.Join(path, n.glob)); len(m) == 0 {
			return "", fmt.Errorf("page tests need %s: not found under %s; install: PLAYWRIGHT_BROWSERS_PATH=%s node %s install %s",
				n.kind, path, path, pwCLI, strings.ToLower(n.kind))
		}
	}
	return path, nil
}

// browserThreadEnv keeps WebKit's helper threads to one each. A worker container has --pids-limit 1024 (docs/SECURITY-MODEL.md) and
// threads count against it (so GOMAXPROCS is capped too: op nodes and test binaries are Go); at the defaults one web process per context takes about sixty on a many-core host, and the run dies with
// "Resource temporarily unavailable" (std::system_error from pthread_create) and a "Page crashed".
var browserThreadEnv = []string{
	"WEBKIT_SKIA_CPU_PAINTING_THREADS=1",
	"JSC_numberOfGCMarkers=1",
	"JSC_numberOfDFGCompilerThreads=1",
	"JSC_numberOfFTLCompilerThreads=1",
	"GOMAXPROCS=4",
}

// hasWire reports whether e2e/wire is selected; wire runs stay unfiltered on 1 lane.
func hasWire(jobs []job) bool {
	for _, j := range jobs {
		d := pkgDir(j.pkg)
		if d == "e2e/wire" || strings.HasPrefix(d, "e2e/wire/") {
			return true
		}
	}
	return false
}

// kvmHost refuses a --kvm run where no VM can start: off Linux, or without read and write access to /dev/kvm.
func kvmHost() error {
	if runtime.GOOS != "linux" {
		return errors.New("--kvm runs only on a Linux KVM host")
	}
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("--kvm needs read and write access to /dev/kvm: %w", err)
	}
	return f.Close()
}

// canRunRealPass returns "" when this host can run the real-engine pass (Linux KVM and a working docker daemon),
// else a short reason for skipping it.
func canRunRealPass(ctx context.Context) string {
	if err := kvmHost(); err != nil {
		return err.Error()
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(pctx, "docker", "info").Run(); err != nil {
		return fmt.Sprintf("docker info: %v", err)
	}
	return ""
}

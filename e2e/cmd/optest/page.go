package main

import (
	"fmt"
	"os/exec"
	"path"
	"strings"
	"sync"
)

// hostRefusal is what optest says when a page package would have to run without a container runtime.
const hostRefusal = "page tests run in the box: go run ./e2e/cmd/optest run --pkg ./e2e/page/<pkg>"

func pkgDir(pkg string) string {
	pkg = strings.TrimPrefix(pkg, "barelyworkingcode/operator/")
	return path.Clean(strings.TrimPrefix(pkg, "./"))
}

func isPagePkg(pkg string) bool {
	d := pkgDir(pkg)
	return d == "e2e/page" || strings.HasPrefix(d, "e2e/page/")
}

func isSerialPkg(pkg string) bool { return strings.HasPrefix(pkgDir(pkg), "e2e/page/serial/") }

// isPasskeyPkg names the packages that need the Chromium image.
func isPasskeyPkg(pkg string) bool { return isPagePkg(pkg) && path.Base(pkgDir(pkg)) == "passkey" }

// hasPasskey is true when a selected package needs the Chromium image.
func hasPasskey(jobs []job) bool {
	for _, j := range jobs {
		if isPasskeyPkg(j.pkg) {
			return true
		}
	}
	return false
}

func hasPage(jobs []job) bool {
	for _, j := range jobs {
		if isPagePkg(j.pkg) {
			return true
		}
	}
	return false
}

// boxPageWidth is how many page packages run at once in the box.
const boxPageWidth = 2

// phases splits the jobs, by index, into the CLI packages, the page packages that may run two at once, and the serial page packages.
func phases(jobs []job) (cli, par, serial []int) {
	for i, j := range jobs {
		switch {
		case isSerialPkg(j.pkg):
			serial = append(serial, i)
		case isPagePkg(j.pkg):
			par = append(par, i)
		default:
			cli = append(cli, i)
		}
	}
	return
}

// checkPage refuses what the box cannot run yet and what has no runtime to run in. It runs before anything is built.
func checkPage(jobs []job, runtimeBin string) error {
	if hasPage(jobs) {
		if _, err := exec.LookPath(runtimeBin); err != nil {
			return fmt.Errorf("%s: no container runtime (%s): %w", hostRefusal, runtimeBin, err)
		}
	}
	return nil
}

// runPhases runs the test binaries in order. The CLI packages run first and alone, then the page packages (at most width browsers at once):
// browsers beside the CLI packages loaded op1 and the box enough to make timed CLI waits and page layouts flake (story 18b). Then the
// "// order: last" tests, then the serial page packages. settle runs between the CLI and page phases when both exist.
func runPhases(jobs []job, width int, main, last []phase, exec1 func([]string) error, settle func() error) error {
	cliIdx, _, _ := phases(jobs)
	for _, ph := range main {
		if isPagePkg(jobs[ph.ni].pkg) {
			continue
		}
		if err := exec1(ph.args); err != nil {
			return err
		}
	}
	if hasPage(jobs) && len(cliIdx) > 0 {
		// The page phase starts on op1-op3 alone: the Status pane counts every node and session of the mesh.
		if err := settle(); err != nil {
			return err
		}
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		sem      = make(chan struct{}, width)
	)
	for _, ph := range main {
		if !isPagePkg(jobs[ph.ni].pkg) || isSerialPkg(jobs[ph.ni].pkg) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(a []string) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := exec1(a); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(ph.args)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	for _, ph := range last {
		if err := exec1(ph.args); err != nil {
			return err
		}
	}
	for _, ph := range main {
		if isSerialPkg(jobs[ph.ni].pkg) {
			if err := exec1(ph.args); err != nil {
				return err
			}
		}
	}
	return nil
}

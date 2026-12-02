package krun

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"barelyworkingcode/operator/internal/container"
)

const kvmPath = "/dev/kvm"

// krunPaths are where podman looks for a runtime called krun besides PATH.
var krunPaths = []string{"/usr/bin/krun", "/usr/local/bin/krun"}

type unavailable struct{ why string }

func (e unavailable) Error() string        { return "krun is not available: " + e.why }
func (e unavailable) Is(target error) bool { return target == container.ErrUnavailable }

// missingPodman matches ErrNotInstalled, so the install advice is the hint, and words itself for podman.
type missingPodman struct{ bin string }

func (e missingPodman) Error() string { return "krun is not available: " + e.bin + " is not installed" }
func (e missingPodman) Is(target error) bool {
	return target == container.ErrNotInstalled || target == container.ErrUnavailable
}

// Check names the first missing piece: podman, the libkrun runtime, or access to /dev/kvm.
func (r *Runtime) Check(ctx context.Context) error {
	return check(runtime.GOOS, probes{
		lookPath: exec.LookPath,
		stat:     func(p string) bool { _, err := os.Stat(p); return err == nil },
		openKVM:  openKVM,
		bin:      r.bin,
	})
}

type probes struct {
	lookPath func(string) (string, error)
	stat     func(string) bool
	openKVM  func() error
	bin      string
}

func check(goos string, p probes) error {
	if goos != "linux" {
		return unavailable{"the krun engine runs on Linux only; on a Mac `--isolation vm` uses Apple's container"}
	}
	if _, err := p.lookPath(p.bin); err != nil {
		return missingPodman{p.bin}
	}
	if _, err := p.lookPath(runtimeName); err != nil && !anyStat(p.stat, krunPaths) {
		return unavailable{"the libkrun runtime is not installed (no krun next to podman)"}
	}
	if err := p.openKVM(); err != nil {
		if os.IsNotExist(err) {
			return unavailable{kvmPath + " does not exist: this machine has no KVM, or virtualization is off"}
		}
		return unavailable{"this account cannot use " + kvmPath + " (" + err.Error() + ")"}
	}
	return nil
}

func anyStat(stat func(string) bool, paths []string) bool {
	for _, p := range paths {
		if stat(p) {
			return true
		}
	}
	return false
}

func openKVM() error {
	f, err := os.OpenFile(kvmPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

// Advice words the fix in the terms of this machine's Linux.
func (r *Runtime) Advice(a container.Advice, arg string) string {
	switch a {
	case container.AdviceInstall:
		return installAdvice(osID())
	case container.AdviceRemoveContainer:
		return "podman rm --force -v " + arg
	case container.AdviceRemoveVolume:
		return "podman volume rm " + arg
	case container.AdviceListImages:
		return "podman image ls"
	}
	return "check that /dev/kvm exists and your account is in the kvm group (run: sudo usermod -aG kvm $USER, then log in again), and that krun is installed: " + installAdvice(osID())
}

func installAdvice(id string) string {
	switch id {
	case "fedora", "rhel", "centos", "rocky", "almalinux":
		return "run: sudo dnf install podman crun-krun"
	case "arch", "manjaro":
		return "run: sudo pacman -S podman crun libkrun"
	}
	return "install podman (run: sudo apt install podman), then a crun built with libkrun as `krun`: this distribution has no package for it, see docs/DEVELOP.md (krun engine)"
}

// osID is the ID of /etc/os-release, "" when unreadable.
func osID() string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "ID="); ok {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return ""
}

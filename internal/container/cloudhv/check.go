package cloudhv

import (
	"context"
	"fmt"
	"os"
	"runtime"
)

// setupHint is the fix for a piece the host's one-time setup provides.
const setupHint = "run scripts/vm-host-setup.sh as root on this host"

// binHints say how to get each tool the engine runs.
var binHints = map[string]string{
	chBin:      setupHint + " (it installs the pinned cloud-hypervisor in /usr/local/bin)",
	buildahBin: "install buildah (Debian: apt install buildah)",
	"mke2fs":   "install e2fsprogs",
}

// Check names the first missing piece and its fix; each one is exit 5, and nothing falls back to another engine.
func (r *Runtime) Check(context.Context) error {
	if runtime.GOOS != "linux" {
		return unavailable("check", "the cloudhv engine runs on Linux only")
	}
	if r.dir == "" {
		return unavailable("check", "op's state folder is not known")
	}
	if err := r.host.openKVM(); err != nil {
		return unavailable("check", "no read and write access to /dev/kvm (%v); fix: add the account that runs op to group kvm, then start the node again", err)
	}
	bins := []string{chBin, buildahBin}
	if noNet {
		bins = []string{chBin}
	}
	for _, bin := range bins {
		if _, err := r.host.lookPath(bin); err != nil {
			return notInstalled(bin)
		}
	}
	if _, err := r.findMke2fs(); err != nil {
		return err
	}
	if err := r.host.stat(r.kernel); err != nil {
		return unavailable("check", "the guest kernel %s is missing; fix: %s", r.kernel, setupHint)
	}
	if noNet {
		return nil
	}
	_, err := r.usablePool()
	return err
}

// usablePool is the pool's slots whose TAP is up on this host and owned by the account that runs op: the
// only ones a VMM can open without CAP_NET_ADMIN.
func (r *Runtime) usablePool() ([]slot, error) {
	pool, err := r.readPool()
	if err != nil {
		return nil, err
	}
	uid := os.Getuid()
	var usable []slot
	for _, s := range pool {
		if owner, err := r.host.tapOwner(s.Tap); err == nil && owner == uid {
			usable = append(usable, s)
		}
	}
	if len(usable) == 0 {
		return nil, unavailable("check", "no TAP of the pool %s (%s and %d more) is there and owned by uid %d; fix: %s, or start op-vm-net.service",
			r.pool, pool[0].Tap, len(pool)-1, uid, setupHint)
	}
	return usable, nil
}

// missingBin is a tool the engine needs that is not installed. It matches ErrNotInstalled and ErrUnavailable,
// as container.NotInstalled does, without that error's Docker wording.
type missingBin struct{ bin string }

func (e missingBin) Error() string {
	return fmt.Sprintf("cloudhv: the %s binary is not on PATH; fix: %s", e.bin, binHints[e.bin])
}

func notInstalled(bin string) error { return missingBin{bin} }

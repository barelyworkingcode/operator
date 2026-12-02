package cloudhv

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

// slot is one TAP of the pool the host's setup made: the device, owned by the account that runs op, and the
// guest's fixed address on it.
type slot struct {
	Tap, IP, GW, Mask, MAC, DNS1, DNS2 string
}

var tapName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)

// parsePool reads the pool file: one slot a line, "SLOT TAP IP IP/PREFIX GW MAC DNS1 DNS2"; # starts a comment.
func parsePool(b []byte) ([]slot, error) {
	var pool []slot
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		bad := func(what string) error { return fmt.Errorf("line %d of the TAP pool: %s", i+1, what) }
		if len(f) != 8 {
			return nil, bad("not SLOT TAP IP IP/PREFIX GW MAC DNS1 DNS2")
		}
		if !tapName.MatchString(f[1]) {
			return nil, bad("TAP " + f[1] + " is not a device name")
		}
		ip, ipnet, err := net.ParseCIDR(f[3])
		if err != nil || ip.To4() == nil || ip.String() != f[2] {
			return nil, bad(f[3] + " is not the IPv4 address " + f[2] + " with its prefix")
		}
		for _, a := range []string{f[4], f[6], f[7]} {
			if p := net.ParseIP(a); p == nil || p.To4() == nil {
				return nil, bad(a + " is not an IPv4 address")
			}
		}
		if _, err := net.ParseMAC(f[5]); err != nil {
			return nil, bad(f[5] + " is not a MAC address")
		}
		pool = append(pool, slot{Tap: f[1], IP: f[2], GW: f[4], Mask: net.IP(ipnet.Mask).String(), MAC: f[5], DNS1: f[6], DNS2: f[7]})
	}
	if len(pool) == 0 {
		return nil, errors.New("the TAP pool has no slot")
	}
	return pool, nil
}

func (r *Runtime) readPool() ([]slot, error) {
	b, err := os.ReadFile(r.pool)
	if err != nil {
		return nil, unavailable("pool", "cannot read the TAP pool %s (%v); fix: %s", r.pool, err, setupHint)
	}
	pool, err := parsePool(b)
	if err != nil {
		return nil, unavailable("pool", "%s: %v; fix: %s", r.pool, err, setupHint)
	}
	return pool, nil
}

// leases records which VM holds which TAP: one file a TAP, holding the VM's name, under one lock.
// A VM holds its TAP while its VMM runs; a lease whose VM is gone or not running is free again.
type leases struct{ dir string }

func (r *Runtime) leases() leases { return leases{dir: filepath.Join(r.dir, "leases")} }

// leaseGrace is how long a fresh lease counts as held before its VMM runs: Start leases, then launches.
const leaseGrace = bootWait

func (l leases) lock() (func(), error) {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return nil, err
	}
	return lockFile(filepath.Join(l.dir, ".lock"))
}

// acquire gives owner the first free slot of pool, or the one it holds already. Two VMs never share a TAP:
// the choice and the write are made under the lock.
func (l leases) acquire(owner string, pool []slot, alive func(string) bool) (slot, error) {
	unlock, err := l.lock()
	if err != nil {
		return slot{}, err
	}
	defer unlock()
	for _, s := range pool {
		path := filepath.Join(l.dir, s.Tap)
		b, err := os.ReadFile(path)
		holder := strings.TrimSpace(string(b))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return slot{}, err
		case holder == owner:
		case alive(holder) || young(path):
			continue
		}
		if err := atomicfile.Write(path, []byte(owner+"\n"), 0o600); err != nil {
			return slot{}, err
		}
		return s, nil
	}
	return slot{}, unavailable("start", "every TAP of the pool (%d) is held by a running VM", len(pool))
}

func young(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && time.Since(fi.ModTime()) < leaseGrace
}

// release frees every TAP owner holds.
func (l leases) release(owner string) error { return l.free(owner, false) }

// releaseStale frees the TAPs owner holds longer than a start may take: a reader that finds the VMM not running
// must not free the TAP of a start that has leased it and not launched the VMM yet.
func (l leases) releaseStale(owner string) error { return l.free(owner, true) }

func (l leases) free(owner string, staleOnly bool) error {
	unlock, err := l.lock()
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(l.dir, e.Name())
		if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == owner && !(staleOnly && young(path)) {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

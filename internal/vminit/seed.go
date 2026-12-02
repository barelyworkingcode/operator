// Package vminit is PID 1 of a worker VM (op vm-init) and the host's side of the VM's vsock channel.
package vminit

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// SeedFile is where the seed sits on the seed disk (/dev/vdc): a small read-only ext4 the host makes fresh
// for each boot. op vm-init mounts it read-only, reads it and unmounts it, so the guest never sees it.
const SeedFile = "seed/vm.json"

// Seed is what the host hands one VM at boot. It holds the first channel token, so it never goes on the
// kernel command line or into an environment.
type Seed struct {
	HostKeySHA256 string `json:"host_key_sha256"` // hex SHA-256 of the VM's host key: OP_HOST_KEY_SHA256
	ChannelToken  string `json:"channel_token"`   // the first token of the vsock channel
	ChannelPort   uint32 `json:"channel_port"`    // the guest vsock port the node listens on
	TZ            string `json:"tz,omitempty"`    // the zone name set as $TZ; "" sets none
	// Env is the image's own ENV lines, NAME=value; the names op vm-init sets itself win over them.
	Env []string `json:"env,omitempty"`
	// Mounts are read-only disks the host made from a folder (the project's mirror), mounted at Target.
	Mounts []SeedMount `json:"mounts,omitempty"`
}

// SeedMount is one read-only ext4 disk of the VM: Device is /dev/vdd or later (vda to vdc are the base, the
// VM's own disk and the seed disk).
type SeedMount struct {
	Device string `json:"device"`
	Target string `json:"target"`
}

// ParseSeed reads and checks a seed. Unknown keys are refused, so a misspelt one is not silently dropped.
func ParseSeed(b []byte) (Seed, error) {
	var s Seed
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Seed{}, fmt.Errorf("the seed is not seed JSON: %w", err)
	}
	if k, err := hex.DecodeString(s.HostKeySHA256); err != nil || len(k) != 32 {
		return Seed{}, fmt.Errorf("the seed's host_key_sha256 is not 64 hex digits")
	}
	if len(s.ChannelToken) < 32 || len(s.ChannelToken) > 128 || strings.ContainsAny(s.ChannelToken, " \t\r\n") {
		return Seed{}, fmt.Errorf("the seed's channel_token is not 32 to 128 characters without spaces")
	}
	// 0xFFFFFFFF is VMADDR_PORT_ANY; ports below 1024 are privileged in the guest.
	if s.ChannelPort < 1024 || s.ChannelPort == 0xFFFFFFFF {
		return Seed{}, fmt.Errorf("the seed's channel_port %d is not a vsock port from 1024", s.ChannelPort)
	}
	for _, r := range s.TZ {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/_+-", r)) {
			return Seed{}, fmt.Errorf("the seed's tz %q is not a zone name", s.TZ)
		}
	}
	for _, e := range s.Env {
		if name, _, ok := strings.Cut(e, "="); !ok || !envName.MatchString(name) || strings.ContainsRune(e, 0) {
			return Seed{}, fmt.Errorf("the seed's env entry %q is not NAME=value", e)
		}
	}
	for _, m := range s.Mounts {
		if !mountDevice.MatchString(m.Device) || !path.IsAbs(m.Target) || path.Clean(m.Target) != m.Target || reservedTarget(m.Target) {
			return Seed{}, fmt.Errorf("the seed's mount %s on %s is not a disk from /dev/vdd on a free folder", m.Device, m.Target)
		}
	}
	return s, nil
}

// publicDNS is the resolver a VM uses when the kernel's ip= names none.
const publicDNS = "nameserver 1.1.1.1\nnameserver 9.9.9.9\n"

// resolvConf is /etc/resolv.conf from /proc/net/pnp, where the kernel's ip= writes the nameservers it was given.
func resolvConf(pnp []byte) []byte {
	var b strings.Builder
	for _, line := range strings.Split(string(pnp), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "nameserver" && f[1] != "0.0.0.0" {
			b.WriteString("nameserver " + f[1] + "\n")
		}
	}
	if b.Len() == 0 {
		return []byte(publicDNS)
	}
	return []byte(b.String())
}

// readSeed reads and checks the seed of the seed disk mounted at dir.
func readSeed(dir string) (Seed, error) {
	raw, err := os.ReadFile(filepath.Join(dir, SeedFile))
	if err != nil {
		return Seed{}, fmt.Errorf("read the seed: %w", err)
	}
	return ParseSeed(raw)
}

var (
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	mountDevice = regexp.MustCompile(`^/dev/vd[d-z]$`)
)

// reservedTarget is a folder op vm-init or the kernel owns: a seed mount may not cover it.
func reservedTarget(target string) bool {
	for _, r := range []string{"/", "/dev", "/proc", "/sys", "/run", "/tmp", "/etc", "/usr", "/home", "/work"} {
		if target == r || r != "/" && strings.HasPrefix(target, r+"/") {
			return true
		}
	}
	return false
}

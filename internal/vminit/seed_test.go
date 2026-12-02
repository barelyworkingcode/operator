package vminit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A seed the host writes on the seed disk parses, and the kernel's ip= nameservers become resolv.conf.
func TestParseSeedOK(t *testing.T) {
	sum, tok := strings.Repeat("ab", 32), strings.Repeat("c", 64)
	dir := t.TempDir() // the seed disk as vm-init mounts it
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(SeedFile)), 0o700); err != nil {
		t.Fatal(err)
	}
	seed := `{"host_key_sha256":"` + sum + `","channel_token":"` + tok + `","channel_port":1024,"tz":"Europe/Zurich","env":["PATH=/usr/local/go/bin:/usr/bin"],"mounts":[{"device":"/dev/vdd","target":"/mirror"}]}`
	if err := os.WriteFile(filepath.Join(dir, SeedFile), []byte(seed), 0o400); err != nil {
		t.Fatal(err)
	}
	s, err := readSeed(dir)
	if err != nil {
		t.Fatalf("readSeed: %v", err)
	}
	if s.HostKeySHA256 != sum || s.ChannelToken != tok || s.ChannelPort != 1024 || s.TZ != "Europe/Zurich" || len(s.Env) != 1 || len(s.Mounts) != 1 || s.Mounts[0].Target != "/mirror" {
		t.Errorf("seed %+v", s)
	}
	pnp := "#PROTO: DHCP\ndomain lab\nnameserver 192.0.2.53\nnameserver 0.0.0.0\n"
	if got := string(resolvConf([]byte(pnp))); got != "nameserver 192.0.2.53\n" {
		t.Errorf("resolv.conf from pnp: %q", got)
	}
	if got := string(resolvConf(nil)); got != publicDNS {
		t.Errorf("resolv.conf with no pnp: %q", got)
	}
}

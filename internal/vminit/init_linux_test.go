package vminit

import (
	"slices"
	"strings"
	"testing"
)

// The node's environment keeps the image's own ENV and PATH, and only vm-init sets the OP_ names.
func TestNodeEnvOK(t *testing.T) {
	s := Seed{HostKeySHA256: strings.Repeat("a", 64), ChannelPort: 7799,
		Env: []string{"PATH=/usr/local/go/bin:/usr/bin", "GOFLAGS=-mod=mod", "OP_CHANNEL_PORT=7799", "OP_WORKERS=host", "HOME=/root"}}
	env := nodeEnv(s)
	for _, want := range []string{"PATH=/usr/local/go/bin:/usr/bin", "GOFLAGS=-mod=mod", "HOME=/home/dev", "OP_CHANNEL_VSOCK_PORT=7799", "OP_CONTAINER=1"} {
		if !slices.Contains(env, want) {
			t.Errorf("node env lacks %s: %v", want, env)
		}
	}
	for _, e := range env {
		if name, _, _ := strings.Cut(e, "="); name == "OP_CHANNEL_PORT" || name == "OP_WORKERS" || e == "HOME=/root" {
			t.Errorf("node env holds the image's %s: %v", e, env)
		}
	}
}

package port

// verb: port share rm
// owns: internal/cli/port/, internal/portmap/

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPortShareRmOK(t *testing.T) {
	t.Parallel()
	r := newShareRig(t, "port-share-rm")
	r.define()
	if !r.exchange() {
		t.Fatal("dial through the shared local port did not reach the echo service")
	}
	if res := r.n.Op(t, "port", "share", "rm", r.name(), "--json"); res.Exit != 0 {
		t.Fatalf("share rm: exit %d: %s%s", res.Exit, res.Stdout, res.Stderr)
	}
	for _, got := range r.ls() {
		if got.Name == r.name() {
			t.Fatal("ls still lists ai after rm")
		}
	}
	fx.Eventually(t, 15*time.Second, func() bool { return !r.exchange() })
}

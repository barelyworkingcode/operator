package port

// verb: port share disable
// owns: internal/cli/port/, internal/portmap/

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPortShareDisableOK(t *testing.T) {
	t.Parallel()
	r := newShareRig(t, "port-share-disable")
	r.define()
	if !r.exchange() {
		t.Fatal("dial through the shared local port did not reach the echo service")
	}
	r.n.MustOp(t, "port", "share", "disable", r.name())
	fx.Eventually(t, 15*time.Second, func() bool { return !r.exchange() })
	for _, got := range r.ls() {
		if got.Name == r.name() && got.Enabled {
			t.Fatal("ls still shows ai enabled after disable")
		}
	}
}

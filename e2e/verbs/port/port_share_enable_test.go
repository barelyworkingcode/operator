package port

// verb: port share enable
// owns: internal/cli/port/, internal/portmap/

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPortShareEnableOK(t *testing.T) {
	t.Parallel()
	r := newShareRig(t, "port-share-enable")
	r.define()
	r.n.MustOp(t, "port", "share", "disable", r.name())
	fx.Eventually(t, 15*time.Second, func() bool { return !r.exchange() })
	r.n.MustOp(t, "port", "share", "enable", r.name())
	fx.Eventually(t, 15*time.Second, r.exchange)
}

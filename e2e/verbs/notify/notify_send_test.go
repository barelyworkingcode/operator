package notify

// verb: notify send
// owns: internal/cli/notify/, internal/notify/

import (
	"testing"
)

func TestNotifySendOK(t *testing.T) {
	t.Parallel()
	n := notifyNode(t)
	n.MustOp(t, "notify", "send", "hello-from-test")
}

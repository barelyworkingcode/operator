package notify

// verb: notify send
// owns: internal/cli/notify/, internal/notify/

import (
	"testing"
)

func TestNotifySendOK(t *testing.T) {
	t.Parallel()
	n := notifyNode(t)
	if r := n.Op(t, "notify", "send", "hello-from-test"); r.Exit != 0 {
		t.Fatalf("notify send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

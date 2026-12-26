package chief

// verb: start chief
// owns: internal/session/stall_recover.go

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestChiefStallRecovers: a root chief stalled in a hung tool call is stopped and resumed by the node, gets the
// message that waited in its inbox, and a recovered notice naming the cut call.
//
// evidence: an agy root chief stayed stalled for 55 minutes on a background tool while an operator message waited.
func TestChiefStallRecovers(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "agystall", fx.NoJoin())
	n.AddTool(t, "local", "agy", "--path", fx.Load(t).Standin)
	n.MustOp(t, "start", "local", "agy", "--dir", n.Home, "--role", "chief", "--name", "chief", "--stall", "2s")
	t.Cleanup(func() { n.Op(t, "kill", "chief") })
	n.WaitState(t, "chief", "idle")

	fifo := fx.MkFIFO(t, "", "tool")
	n.MustOp(t, "send", "chief", "standin tool "+fifo+" sleep 4000")
	n.MustOp(t, "send", "chief", "after the stall")

	fx.Eventually(t, 60*time.Second, func() bool {
		p := n.Op(t, "peek", "chief", "-n", "200")
		return p.Exit == 0 && strings.Contains(p.Stdout, "echo: after the stall") &&
			strings.Contains(p.Stdout, "notice: recovered") && strings.Contains(p.Stdout, "cancelled: bash: sleep 4000")
	})
	if r := n.Op(t, "wait", "chief", "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait chief after the recovery: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

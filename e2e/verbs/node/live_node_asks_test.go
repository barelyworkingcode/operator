package node

// verb: node restart
// owns: internal/cli/nodeupgrade/node_restart.go, internal/cli/nodeupgrade/node_swap.go, internal/cli/node/node.go, internal/cli/link/allow.go

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: the chief could restart or stop the owner's live node with no word from the owner.
func TestLiveNodeAsks(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	n.StartChief(t)
	live := []string{"OP_LIVE_STATE_DIR=" + filepath.Join(n.Home, ".op")}
	t.Run("restart", func(t *testing.T) {
		p := n.AsSessionStartEnv(t, "chief", live, "node", "restart", "--live")
		id := n.WaitAsk(t, "chief", "op node restart --live")
		if r := n.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's node restart --live after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return answers(n) })
		// A restart ends the login in memory, so the fixture logs in again with the key it kept.
		c := exec.Command(fx.Bin("fixture"), "login", "--home", n.Home, "--key", filepath.Join(n.Home, ".optest", "passkey.json"))
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("login: %v: %s", err, out)
		}
	})
	t.Run("down", func(t *testing.T) {
		p := n.AsSessionStartEnv(t, "chief", live, "node", "down")
		id := n.WaitAsk(t, "chief", "op node down")
		if r := n.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's node down after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return !answers(n) })
	})
}

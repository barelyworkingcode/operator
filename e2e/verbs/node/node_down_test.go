// Package node holds the verb tests of internal/cli/node and internal/node.
package node

// verb: node down
// owns: internal/cli/node/node.go, internal/node/node.go

import (
	"net"
	"path/filepath"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func answers(n *fx.Node) bool {
	c, err := net.DialTimeout("unix", filepath.Join(n.Home, ".op", "node", "op.sock"), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func TestNodeDownOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	if !answers(n) {
		t.Fatal("node does not answer before down")
	}
	if r := n.OpNoLoginEnv(t, []string{"OP_LIVE_STATE_DIR=" + filepath.Join(n.Home, ".op")}, "node", "down"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if answers(n) {
		t.Fatal("socket still answers after down")
	}
	// No verb starts a node: ps with none answering exits 1 and leaves it down.
	if r := n.Op(t, "ps"); r.Exit != 1 || answers(n) {
		t.Fatalf("ps after down: exit %d (want 1), answers %v: %s%s", r.Exit, answers(n), r.Stdout, r.Stderr)
	}
}

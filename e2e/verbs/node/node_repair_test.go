// Package node holds the verb tests of internal/cli/node and internal/node.
package node

// verb: node repair
// owns: internal/cli/node/node_repair.go, internal/repair/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeRepairOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	if r := n.OpNoLogin(t, "node", "repair", "--live"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

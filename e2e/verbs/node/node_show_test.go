package node

// verb: node show
// owns: internal/cli/node/node.go, internal/node/engine.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeShowOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	if d := showFloor(t, n); d.Isolation == nil || d.Isolation.Minimum != "host" {
		t.Fatalf("a fresh test node: %+v, want the default row, minimum host", d)
	}
}

package node

// verb: node show
// owns: internal/cli/node/node.go, internal/node/engine.go

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeShowOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	// A workers.json from before templates went away still loads.
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "workers.json"), []byte(`{"template":"legacy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := showFloor(t, n); d.Isolation == nil || d.Isolation.Minimum != "host" {
		t.Fatalf("a fresh test node: %+v, want the default row, minimum host", d)
	}
}

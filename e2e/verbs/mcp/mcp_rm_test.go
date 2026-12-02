package mcp

// verb: mcp rm
// owns: internal/cli/mcp/mcp.go, internal/mcp/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestMcpRmOK(t *testing.T) {
	// Serial: the registry is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "mrm")
	add(t, op1, name)
	if r := op1.Op(t, "mcp", "rm", name); r.Exit != 0 {
		t.Fatalf("mcp rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if s, ok := list(t, op1)[name]; ok {
		t.Fatalf("%s is still registered: %+v", name, s)
	}
}

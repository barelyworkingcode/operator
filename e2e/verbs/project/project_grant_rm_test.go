package project

// verb: project grant rm
// owns: internal/cli/project/grant.go, internal/mcp/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectGrantRmOK(t *testing.T) {
	// Serial: the MCP registry and the grant file are one file per node.
	op1 := fx.Load(t).Node(0)
	name, m := fx.Name(t, "prv"), fx.Name(t, "prvm")
	addMCP(t, op1, m)
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	grantCredential(t, op1, name, m)
	if r := op1.Op(t, "project", "grant", "rm", name, m); r.Exit != 0 {
		t.Fatalf("project grant rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := rules(t, op1, name); len(got) != 0 {
		t.Fatalf("grants after revoke: %+v", got)
	}
}

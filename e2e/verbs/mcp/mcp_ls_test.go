package mcp

// verb: mcp ls
// owns: internal/cli/mcp/mcp.go, internal/mcp/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestMcpLsOK(t *testing.T) {
	// Serial: it registers an MCP, and the registry is one file per node.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "mls")
	add(t, op1, name)
	s := list(t, op1)[name]
	if s.State != "ready" || len(s.Tools) != 3 {
		t.Fatalf("mcp ls --json: %+v", s)
	}
	r := op1.Op(t, "mcp", "ls")
	if r.Exit != 0 || !strings.Contains(r.Stdout, name) || !strings.Contains(r.Stdout, "ready") {
		t.Fatalf("text mcp ls: exit %d: %s", r.Exit, r.Stdout)
	}
}

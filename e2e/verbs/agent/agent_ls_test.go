// Package agent holds the verb tests of internal/cli/agent (ls, show).
package agent

// verb: agent ls
// owns: internal/cli/agent/, internal/agent/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestAgentLsOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "als")
	r := n.Op(t, "agent", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("agent ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Agents []struct{ Name, Source, Revision string } `json:"agents"`
	}
	r.JSON(t, &doc)
	if len(doc.Agents) != 0 {
		t.Fatalf("empty node agent ls: got %+v, want none", doc.Agents)
	}
}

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
	var doc struct {
		Agents []struct{ Name, Source, Revision string } `json:"agents"`
	}
	n.MustOpJSON(t, &doc, "agent", "ls", "--json")
	if len(doc.Agents) != 0 {
		t.Fatalf("empty node agent ls: got %+v, want none", doc.Agents)
	}
}

package project

// verb: project rotate
// owns: internal/cli/project/grant.go, internal/mcp/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectRotateOK(t *testing.T) {
	// Serial: the MCP registry and the grant file are one file per node.
	op1 := fx.Load(t).Node(0)
	name, m := fx.Name(t, "prt"), fx.Name(t, "prtm")
	addMCP(t, op1, m)
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	first := grantCredential(t, op1, name, m)
	// grant ls --json shows no credential or date (docs/CLI.md), so the proof is the new credential the verb mints.
	r := op1.Op(t, "project", "rotate", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("project rotate: exit %d: %s", r.Exit, r.Stderr)
	}
	var doc struct {
		Credential string `json:"credential"`
	}
	r.JSON(t, &doc)
	if !credShape.MatchString(doc.Credential) || doc.Credential == first {
		t.Fatal("rotate did not mint a new opmcp_ credential")
	}
	if got := rules(t, op1, name); len(got) != 1 || got[0].MCP != m {
		t.Fatalf("rotate changed the rules: %+v", got)
	}
	t.Run("chief", func(t *testing.T) {
		op1.WaitState(t, "chief", "idle")
		p := op1.AsSessionStart(t, "chief", "project", "rotate", name, "--json")
		id := op1.WaitAsk(t, "chief", "op project rotate")
		if r := op1.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's project rotate after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
}

package project

// verb: project grant add
// owns: internal/cli/project/grant.go, internal/mcp/

import (
	"regexp"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type rule struct {
	MCP     string              `json:"mcp"`
	Tools   []string            `json:"tools"`
	Access  string              `json:"access"`
	Context map[string][]string `json:"context"`
}

var credShape = regexp.MustCompile(`^opmcp_[0-9a-f]{64}$`)

// addMCP registers the stand-in MCP on the node, waits until it is ready and removes it when the test ends.
func addMCP(t *testing.T, n *fx.Node, name string, extra ...string) {
	t.Helper()
	args := append([]string{"mcp", "add", name, "--", fx.Bin("claude"), "mcp"}, extra...)
	n.MustOp(t, args...)
	t.Cleanup(func() { n.Op(t, "mcp", "rm", name) })
	fx.Eventually(t, 30*time.Second, func() bool {
		r := n.Op(t, "mcp", "ls", "--json")
		var doc struct {
			MCPs []struct{ Name, State string } `json:"mcps"`
		}
		r.JSON(t, &doc)
		for _, m := range doc.MCPs {
			if m.Name == name {
				return m.State == "ready"
			}
		}
		return false
	})
}

// rules is op project grant ls --json; a failure prints no stdout, which holds no credential anyway.
func rules(t *testing.T, n *fx.Node, project string) []rule {
	t.Helper()
	var doc struct {
		Rules []rule `json:"rules"`
	}
	n.MustOpJSON(t, &doc, "project", "grant", "ls", project, "--json")
	return doc.Rules
}

// grantCredential grants (extra args go to grant add) and returns the credential the verb minted; it never prints it.
func grantCredential(t *testing.T, n *fx.Node, project, mcp string, extra ...string) string {
	t.Helper()
	var doc struct {
		Credential string `json:"credential"`
	}
	n.MustOpJSON(t, &doc, append([]string{"project", "grant", "add", project, mcp, "--json"}, extra...)...)
	return doc.Credential
}

func TestProjectGrantAddOK(t *testing.T) {
	// Serial: the MCP registry and the grant file are one file per node.
	op1 := fx.Load(t).Node(0)
	name, m := fx.Name(t, "pg"), fx.Name(t, "pgm")
	addMCP(t, op1, m)
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	if c := grantCredential(t, op1, name, m); !credShape.MatchString(c) {
		t.Fatal("the first grant minted no opmcp_ credential")
	}
	got := rules(t, op1, name)
	if len(got) != 1 || got[0].MCP != m || got[0].Access != "write" || len(got[0].Tools) != 3 {
		t.Fatalf("project grant ls: %+v", got)
	}
	op1.MustOp(t, "project", "grant", "add", name, m, "--tool", "read_note", "--json")
	if got = rules(t, op1, name); len(got) != 1 || len(got[0].Tools) != 1 || got[0].Tools[0] != "read_note" {
		t.Fatalf("project grant ls after --tool: %+v", got)
	}
}

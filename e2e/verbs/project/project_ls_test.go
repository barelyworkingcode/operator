package project

// verb: project ls
// owns: internal/cli/project/project.go, internal/project/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func lsNames(t *testing.T, n *fx.Node, args ...string) map[string]bool {
	t.Helper()
	var doc struct {
		Projects []record `json:"projects"`
	}
	n.MustOpJSON(t, &doc, append([]string{"project", "ls"}, append(args, "--json")...)...)
	m := map[string]bool{}
	for _, p := range doc.Projects {
		m[p.Name] = true
	}
	return m
}

func TestProjectLsOK(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	a, b := fx.Name(t, "pls"), fx.Name(t, "plsb")
	create(t, op1, a, "--dir", t.TempDir(), "--tool", "claude", "--node", op1.Name)
	create(t, op1, b, "--dir", t.TempDir(), "--tool", "claude", "--node", op2.Name)
	op1.MustOp(t, "node", "sync", op2.Name)
	if !lsNames(t, op1)[a] {
		t.Fatalf("project ls does not list %s", a)
	}
	if got := lsNames(t, op1, op2.Name); !got[b] || got[a] {
		t.Fatalf("project ls %s: %v", op2.Name, got)
	}
}

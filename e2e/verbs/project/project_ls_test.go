package project

// verb: project ls
// owns: internal/cli/project/project.go, internal/project/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func lsNames(t *testing.T, n *fx.Node, args ...string) map[string]bool {
	t.Helper()
	r := n.Op(t, append([]string{"project", "ls"}, append(args, "--json")...)...)
	if r.Exit != 0 {
		t.Fatalf("project ls %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Projects []record `json:"projects"`
	}
	r.JSON(t, &doc)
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
	if r := op1.Op(t, "node", "sync", op2.Name); r.Exit != 0 {
		t.Fatalf("node sync %s: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	if !lsNames(t, op1)[a] {
		t.Fatalf("project ls does not list %s", a)
	}
	if got := lsNames(t, op1, op2.Name); !got[b] || got[a] {
		t.Fatalf("project ls %s: %v", op2.Name, got)
	}
}

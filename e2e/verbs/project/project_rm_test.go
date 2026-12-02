package project

// verb: project rm
// owns: internal/cli/project/project.go, internal/project/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectRmOK(t *testing.T) {
	// Serial: it adds a secret, and the secret store is one file per node.
	op1 := fx.Load(t).Node(0)
	name, sec := fx.Name(t, "prm"), fx.Name(t, "prms")
	addSecret(t, op1, sec, fx.Name(t, "optest-fake"))
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude", "--secret", sec+"=env:PRM_VAR")
	if r := op1.Op(t, "project", "rm", name); r.Exit != 0 {
		t.Fatalf("project rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "show", name); r.Exit != 3 {
		t.Fatalf("%s is still there: show exit %d", name, r.Exit)
	}
	r := op1.Op(t, "secret", "ls", "--json")
	if r.Exit != 0 || !strings.Contains(r.Stdout, sec) {
		t.Fatalf("secret %s is gone after project rm: exit %d", sec, r.Exit)
	}
}

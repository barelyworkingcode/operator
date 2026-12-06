package project

// verb: project show
// owns: internal/cli/project/project.go, internal/project/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectShowOK(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name, dir := fx.Name(t, "pshow"), t.TempDir()
	create(t, op1, name, "--dir", dir, "--tool", "claude")
	if r := op1.MustOp(t, "project", "show", name); !strings.Contains(r.Stdout, name) || !strings.Contains(r.Stdout, dir) {
		t.Fatalf("project show: %s%s", r.Stdout, r.Stderr)
	}
}

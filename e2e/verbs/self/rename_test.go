package self

// verb: rename
// owns: internal/cli/self/self.go, internal/session/self.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestRenameOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	title := fx.Name(t, "title")
	if r := op1.Op(t, "rename", name, title); r.Exit != 0 {
		t.Fatalf("rename: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := row(t, op1, name).Title; got != title {
		t.Fatalf("title %q, want %q", got, title)
	}
}

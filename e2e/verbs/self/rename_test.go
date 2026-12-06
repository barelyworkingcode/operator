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
	op1.MustOp(t, "rename", name, title)
	if got := row(t, op1, name).Title; got != title {
		t.Fatalf("title %q, want %q", got, title)
	}
}

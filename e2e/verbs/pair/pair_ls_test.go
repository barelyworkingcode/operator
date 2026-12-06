package pair

// verb: pair ls
// owns: internal/cli/pair/pair.go, internal/session/pair.go, internal/authz/pairs.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// op2 lists the pair it holds.
func TestPairLsOK(t *testing.T) {
	t.Parallel()
	op2 := fx.Load(t).Node(1)
	a, b := op2.Session(t), op2.Session(t)
	op2.MustOp(t, "pair", "add", a, b)
	if !has(t, op2, a, b) {
		t.Fatalf("op2 pairs does not list %s and %s", a, b)
	}
}

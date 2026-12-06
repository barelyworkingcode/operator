package pair

// verb: pair rm
// owns: internal/cli/pair/pair.go, internal/session/pair.go, internal/authz/pairs.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPairRmOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	a, b := op1.Session(t), op1.Session(t)
	op1.MustOp(t, "pair", "add", a, b)
	op1.MustOp(t, "pair", "rm", a, b)
	if has(t, op1, a, b) {
		t.Fatalf("pair of %s and %s is still listed", a, b)
	}
}

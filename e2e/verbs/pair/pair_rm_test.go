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
	if r := op1.Op(t, "pair", "add", a, b); r.Exit != 0 {
		t.Fatalf("pair: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "pair", "rm", a, b); r.Exit != 0 {
		t.Fatalf("unpair: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if has(t, op1.Op(t, "pair", "ls", "--json"), a, b) {
		t.Fatalf("pair of %s and %s is still listed", a, b)
	}
}

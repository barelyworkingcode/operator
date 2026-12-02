// Package cancel holds the verb tests of internal/cli/cancel.
package cancel

// verb: cancel
// owns: internal/cli/cancel/, internal/session/cancel.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestCancelOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.Hold(t, name)
	if r := op1.Op(t, "cancel", name); r.Exit != 0 {
		t.Fatalf("cancel: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "wait", name, "--timeout", "10s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

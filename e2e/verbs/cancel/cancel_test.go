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
	op1.MustOp(t, "cancel", name)
	op1.MustOp(t, "wait", name, "--timeout", "10s")
}

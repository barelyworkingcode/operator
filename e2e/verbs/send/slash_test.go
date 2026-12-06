package send

// verb: slash
// owns: internal/cli/send/slash.go, internal/session/slash.go, internal/session/clear.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestSlashOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t, fx.Message("hello"))
	op1.MustOp(t, "wait", name, "--timeout", "30s")
	op1.MustOp(t, "slash", name, "/clear")
}

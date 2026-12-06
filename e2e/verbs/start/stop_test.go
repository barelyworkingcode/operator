package start

// verb: stop
// owns: internal/cli/start/start.go, internal/session/service.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestStopOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.MustOp(t, "stop", name)
	if row := op1.WaitState(t, name, "exited"); row.Name != name {
		t.Fatalf("row %+v", row)
	}
}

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
	if r := op1.Op(t, "stop", name); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if row := op1.WaitState(t, name, "exited"); row.Name != name {
		t.Fatalf("row %+v", row)
	}
}

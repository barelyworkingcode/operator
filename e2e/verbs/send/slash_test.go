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
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "slash", name, "/clear"); r.Exit != 0 {
		t.Fatalf("slash: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

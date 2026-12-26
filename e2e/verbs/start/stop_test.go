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
	// `chief` stops the root chief whatever it is called.
	n := fx.Load(t).StartNode(t, "opchief", fx.NoJoin())
	c := fx.Name(t, "ch")
	n.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", c, "--role", "chief")
	t.Cleanup(func() { n.Op(t, "kill", c) })
	n.WaitState(t, c, "idle")
	var doc struct {
		Target  string `json:"target"`
		State   string `json:"state"`
		Changed bool   `json:"changed"`
	}
	n.MustOpJSON(t, &doc, "stop", "chief", "--json")
	if doc.Target != "local/"+c || doc.State != "exited" || !doc.Changed {
		t.Fatalf("stop chief: %+v, want local/%s exited changed", doc, c)
	}
}

package service

// verb: service rm
// owns: internal/cli/service/, internal/service/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestServiceRmOK(t *testing.T) {
	// Serial: services.json is one file per node.
	op1 := fx.Load(t).Node(0)
	iface := fx.Name(t, "srm") + "/1"
	add(t, op1, iface)
	if r := op1.Op(t, "service", "rm", iface); r.Exit != 0 {
		t.Fatalf("service rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if _, ok := list(t, op1)[iface]; ok {
		t.Fatalf("%s is still offered", iface)
	}
}

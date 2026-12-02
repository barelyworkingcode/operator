package service

// verb: service ls
// owns: internal/cli/service/, internal/service/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestServiceLsOK(t *testing.T) {
	// Serial: it registers services, and services.json is one file per node.
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	local, remote := fx.Name(t, "sls")+"/1", fx.Name(t, "slr")+"/1"
	add(t, op1, local)
	add(t, op2, remote)
	if _, ok := list(t, op1)[local]; !ok {
		t.Fatalf("service ls does not list %s", local)
	}
	r := op1.Op(t, "service", "ls")
	if r.Exit != 0 || !strings.Contains(r.Stdout, local) {
		t.Fatalf("text service ls: exit %d: %s", r.Exit, r.Stdout)
	}
	s, ok := list(t, op1, op2.Name)[remote]
	if !ok {
		t.Fatalf("service ls --host %s does not list %s", op2.Name, remote)
	}
	if len(s.Cmd) != 0 {
		t.Fatalf("a peer descriptor carries the command line: %q", s.Cmd)
	}
}

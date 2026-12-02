package tool

// verb: tool config default
// owns: internal/cli/tool/config.go, internal/hosts/hosts.go, internal/session/tools.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolConfigDefaultOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tcd")
	addConfigs(t, op1, name, "ubuntu", "anthropic")
	if r := op1.Op(t, "tool", "config", "default", name, "anthropic"); r.Exit != 0 {
		t.Fatalf("config default: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, _ := record1(t, op1, name); got.Default != "anthropic" {
		t.Fatalf("default is %q, want anthropic", got.Default)
	}
}

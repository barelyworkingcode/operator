package tool

// verb: tool config default
// owns: internal/cli/tool/config.go, internal/hosts/hosts.go, internal/session/tools.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolConfigDefaultOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tcd")
	addConfigs(t, op1, name, "ubuntu", "anthropic")
	op1.MustOp(t, "tool", "config", "default", name, "anthropic")
	if got, _ := record1(t, op1, name); got.Default != "anthropic" {
		t.Fatalf("default is %q, want anthropic", got.Default)
	}
}

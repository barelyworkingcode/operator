package tool

// verb: tool show
// owns: internal/cli/tool/, internal/session/tools.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolShowOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tshow")
	op1.MustOp(t, "tool", "config", "add", name, "ubuntu", "--model", "qwen3-32b", "--arg", "--thinking", "--env", "PI_X=1")
	r := op1.MustOp(t, "tool", "show", "local", name)
	for _, want := range []string{name, "ubuntu", "qwen3-32b", "--thinking", "PI_X=1"} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("tool show lacks %q: %s", want, r.Stdout)
		}
	}
	// Criterion 4.5: shell is built in, so show answers a built in terminal tool with no record.
	if sh := op1.MustOp(t, "tool", "show", "local", "shell"); !strings.Contains(sh.Stdout, "built in") {
		t.Fatalf("tool show local shell wants the built in line: %s%s", sh.Stdout, sh.Stderr)
	}
	var rec withConfigs
	op1.MustOpJSON(t, &rec, "tool", "show", "local", name, "--json")
	if rec.Name != name || len(rec.Configs) != 1 || rec.Default != "ubuntu" || rec.Configs[0].Model != "qwen3-32b" {
		t.Fatalf("tool show --json is not the record: %+v", rec)
	}
}

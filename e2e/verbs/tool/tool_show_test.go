package tool

// verb: tool show
// owns: internal/cli/tool/, internal/session/tools.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolShowOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tshow")
	if r := op1.Op(t, "tool", "config", "add", name, "ubuntu", "--model", "qwen3-32b", "--arg", "--thinking", "--env", "PI_X=1"); r.Exit != 0 {
		t.Fatalf("config add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op1.Op(t, "tool", "show", "local", name)
	if r.Exit != 0 {
		t.Fatalf("tool show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	for _, want := range []string{name, "ubuntu", "qwen3-32b", "--thinking", "PI_X=1"} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("tool show lacks %q: %s", want, r.Stdout)
		}
	}
	// Criterion 4.5: shell is built in, so show answers a built in terminal tool with no record.
	if sh := op1.Op(t, "tool", "show", "local", "shell"); sh.Exit != 0 || !strings.Contains(sh.Stdout, "built in") {
		t.Fatalf("tool show local shell: exit %d, want 0 with the built in line: %s%s", sh.Exit, sh.Stdout, sh.Stderr)
	}
	r = op1.Op(t, "tool", "show", "local", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("tool show --json: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var rec withConfigs
	r.JSON(t, &rec)
	if rec.Name != name || len(rec.Configs) != 1 || rec.Default != "ubuntu" || rec.Configs[0].Model != "qwen3-32b" {
		t.Fatalf("tool show --json is not the record: %+v", rec)
	}
}

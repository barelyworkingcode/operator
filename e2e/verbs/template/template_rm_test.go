package template

// verb: template rm
// owns: internal/cli/template/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTemplateRmOK(t *testing.T) {
	t.Parallel()
	name := newTemplate(t)
	n := fx.Load(t).Node(0)
	if r := n.Op(t, "template", "add", name, "git"); r.Exit != 0 {
		t.Fatalf("add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "template", "rm", name, "git"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if showTemplate(t, name).has("git") {
		t.Fatal("git still in the template")
	}
}

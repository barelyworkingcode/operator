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
	n.MustOp(t, "template", "add", name, "git")
	n.MustOp(t, "template", "rm", name, "git")
	if showTemplate(t, name).has("git") {
		t.Fatal("git still in the template")
	}
}

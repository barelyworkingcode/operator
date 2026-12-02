package template

// verb: template destroy
// owns: internal/cli/template/

import (
	_ "embed"
	"os/exec"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestTemplateDestroyOK.golden
var testTemplateDestroyOKGolden string

func TestTemplateDestroyOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	name := fx.Name(t, "optest-"+f.Run)
	t.Cleanup(func() { n.Op(t, "template", "destroy", name) })
	if r := n.Op(t, "template", "create", name); r.Exit != 0 {
		t.Fatalf("create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "template", "build", name); r.Exit != 0 {
		t.Fatalf("build: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	image := nodeDoc(t, n, name).Image
	if r := n.Op(t, "template", "destroy", name); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "template", "show", name); r.Exit != 3 {
		t.Fatalf("template still there: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if err := exec.Command("docker", "image", "inspect", image).Run(); err == nil {
		t.Fatalf("image %s still exists", image)
	}
	fx.Golden(t, testTemplateDestroyOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<name>", n.Home: "<own>"})
}

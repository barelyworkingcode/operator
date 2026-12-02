package template

// verb: template add
// owns: internal/cli/template/, internal/software/, internal/template/containerfile.go

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTemplateAddOK(t *testing.T) {
	t.Parallel()
	name := newTemplate(t)
	before := showTemplate(t, name)
	if r := fx.Load(t).Node(0).Op(t, "template", "add", name, "pi"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	after := showTemplate(t, name)
	if !after.has("pi") || after.Revision == before.Revision {
		t.Fatalf("after add: %+v (before %s)", after, before.Revision)
	}
	// A tarball recipe with path entries reaches login shells: the Containerfile writes its profile.d script.
	file := filepath.Join(fx.Load(t).Node(0).Home, ".op", "templates", name+".Containerfile")
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), "/etc/profile.d/op-pi.sh") {
		t.Fatalf("%s does not write /etc/profile.d/op-pi.sh: %v", file, err)
	}
}

// A command recipe (the chief's operator-dev edit adds one that installs the page-test browsers) reaches the Containerfile
// as its ENV line, its RUN with the world-readable chmod of its dir, and the check.
// evidence: the worker image has no browsers for page tests.
func TestTemplateAddCommandRecipe(t *testing.T) {
	t.Parallel()
	name := newTemplate(t)
	n := fx.Load(t).Node(0)
	alias := map[string]any{"pwb": map[string]any{
		"kind": "command", "run": "mkdir -p /opt/pwb && echo x > /opt/pwb/f", "dir": "/opt/pwb",
		"env": map[string]string{"PLAYWRIGHT_BROWSERS_PATH": "/opt/pwb"}, "check": "test -f /opt/pwb/f",
	}}
	setRecipe(t, n, name, []string{}, alias)
	if r := n.Op(t, "template", "add", name, "pwb"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	file := filepath.Join(n.Home, ".op", "templates", name+".Containerfile")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ENV PLAYWRIGHT_BROWSERS_PATH=/opt/pwb\n",
		"RUN mkdir -p /opt/pwb && echo x > /opt/pwb/f && chmod -R a+rX '/opt/pwb' && ( test -f /opt/pwb/f )\n",
	} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("%s lacks %q:\n%s", file, want, b)
		}
	}
}

// Package template holds the verb tests of internal/cli/template.
package template

// verb: template create
// owns: internal/cli/template/, internal/template/template.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type tmplDoc struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
	Image    string `json:"image"`
	Software []struct {
		Name string `json:"name"`
	} `json:"software"`
}

func (d tmplDoc) has(name string) bool {
	for _, s := range d.Software {
		if s.Name == name {
			return true
		}
	}
	return false
}

// newTemplate creates an empty run-prefixed template on op1 and destroys it (and its images) when the test ends.
func newTemplate(t *testing.T) string {
	t.Helper()
	f := fx.Load(t)
	n := f.Node(0)
	name := fx.Name(t, "optest-"+f.Run)
	t.Cleanup(func() { n.Op(t, "template", "destroy", name) })
	if r := n.Op(t, "template", "create", name); r.Exit != 0 {
		t.Fatalf("template create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return name
}

func showTemplate(t *testing.T, name string) tmplDoc {
	t.Helper()
	r := fx.Load(t).Node(0).Op(t, "template", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("template show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d tmplDoc
	r.JSON(t, &d)
	return d
}

func TestTemplateCreateOK(t *testing.T) {
	t.Parallel()
	name := newTemplate(t)
	if d := showTemplate(t, name); d.Name != name || d.Revision == "" {
		t.Fatalf("template show: %+v", d)
	}
}

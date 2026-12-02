package template

// verb: template ls
// owns: internal/cli/template/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTemplateLsOK(t *testing.T) {
	// Not parallel: ls reads every template file, and a parallel test destroying its template between the listing and the read makes it exit 3.
	name := newTemplate(t)
	r := fx.Load(t).Node(0).Op(t, "template", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Templates []struct {
			Name   string `json:"name"`
			Recipe string `json:"recipe"`
		} `json:"templates"`
	}
	r.JSON(t, &d)
	for _, e := range d.Templates {
		if e.Name == name {
			if want := showRecipe(t, 0, name).Recipe; !recipeForm.MatchString(e.Recipe) || e.Recipe != want {
				t.Fatalf("ls recipe %q, show recipe %q", e.Recipe, want)
			}
			return
		}
	}
	t.Fatalf("%s not listed: %s", name, r.Stdout)
}

package template

// verb: template show
// owns: internal/cli/template/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

var recipeForm = regexp.MustCompile(`^[0-9a-f]{12}$`)

type recipeDoc struct {
	Recipe  string `json:"recipe"`
	BuiltAt string `json:"built_at"`
}

func showRecipe(t *testing.T, node int, name string) recipeDoc {
	t.Helper()
	var d recipeDoc
	fx.Load(t).Node(node).MustOpJSON(t, &d, "template", "show", name, "--json")
	return d
}

func TestTemplateShowOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	name := newTemplate(t)
	before := showRecipe(t, 0, name)
	if !recipeForm.MatchString(before.Recipe) {
		t.Fatalf("recipe %q is not 12 hex characters", before.Recipe)
	}
	// The same template pulled to another node gives the same recipe.
	f.Node(0).MustOp(t, "node", "sync", f.Node(1).Name)
	if got := showRecipe(t, 1, name); got.Recipe != before.Recipe {
		t.Fatalf("recipe differs across nodes: op1 %s, op2 %s", before.Recipe, got.Recipe)
	}
	f.Node(0).MustOp(t, "template", "add", name, "git")
	d := showTemplate(t, name)
	if d.Revision == "" || !d.has("git") {
		t.Fatalf("show: %+v", d)
	}
	if after := showRecipe(t, 0, name); !recipeForm.MatchString(after.Recipe) || after.Recipe == before.Recipe {
		t.Fatalf("recipe after add %q, before %q: want a new 12-hex value", after.Recipe, before.Recipe)
	}
	// The built-in worker template seeds node-wide state, so it is checked on a node of its own, not op1 to op3.
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	file := filepath.Join(n.Home, ".op", "templates", "worker.json")
	if _, err := os.Stat(file); err == nil {
		t.Fatalf("%s exists before the first show", file)
	}
	var w tmplDoc
	n.MustOpJSON(t, &w, "template", "show", "worker", "--json")
	if len(w.Software) != 5 || !w.has("git") || !w.has("claude") || !w.has("codex") || !w.has("pi") || !w.has("gh") {
		t.Fatalf("worker software: %+v", w.Software)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("show did not create worker.json: %v", err)
	}
	n.MustOp(t, "template", "add", "worker", "go")
	var w2 tmplDoc
	n.MustOpJSON(t, &w2, "template", "show", "worker", "--json")
	if len(w2.Software) != 6 || !w2.has("go") {
		t.Fatalf("worker after add go: %+v", w2.Software)
	}
	var legacy map[string]any
	b, _ := os.ReadFile(file)
	_ = json.Unmarshal(b, &legacy)
	legacy["name"], legacy["mounts"] = "legacy", []any{}
	b, _ = json.Marshal(legacy)
	_ = os.WriteFile(filepath.Join(n.Home, ".op", "templates", "legacy.json"), b, 0o600)
	if lr := n.Op(t, "template", "show", "legacy", "--json"); lr.Exit != 0 || strings.Contains(lr.Stdout, `"mounts"`) {
		t.Fatalf("show legacy template with mounts: exit %d: %s%s", lr.Exit, lr.Stdout, lr.Stderr)
	}
}

// A node that offers no container engine (the chief) still holds and edits templates; only a build needs an engine.
// evidence: op template show/add on the chief exited 5 "does not offer container isolation".
func TestTemplateEditOnNodeWithoutEngine(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	n.MustOp(t, "node", "set", "local", "--isolation", "host", "--offers", "none")
	name := fx.Name(t, "optest-"+f.Run+"-ne")
	for _, args := range [][]string{{"create", name}, {"add", name, "git"}, {"show", name}, {"rm", name, "git"}} {
		n.MustOp(t, append([]string{"template"}, args...)...)
	}
	r := n.Op(t, "template", "build", name)
	if r.Exit != 5 || !strings.Contains(r.Stderr, "does not offer container isolation") {
		t.Fatalf("template build on a node with no engine: exit %d, want 5 naming the missing isolation: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

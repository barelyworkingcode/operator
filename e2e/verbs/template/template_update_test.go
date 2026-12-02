package template

// verb: template update
// owns: internal/cli/template/, internal/template/build.go, internal/template/template.go, internal/fleet/service.go

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type updateDoc struct {
	Template string `json:"template"`
	Recipe   string `json:"recipe"`
	Nodes    []struct {
		Node     string `json:"node"`
		State    string `json:"state"`
		Reason   string `json:"reason"`
		BuildLog string `json:"build_log"`
	} `json:"nodes"`
}

func update(t *testing.T, n *fx.Node, name string) (fx.Result, updateDoc) {
	t.Helper()
	r := n.Op(t, "template", "update", name, "--json")
	var d updateDoc
	if r.Stdout != "" {
		_ = json.Unmarshal([]byte(r.Stdout), &d)
	}
	return r, d
}

// setRecipe rewrites a node's template file with software and aliases the test names.
func setRecipe(t *testing.T, n *fx.Node, name string, software []string, aliases map[string]any) {
	t.Helper()
	file := filepath.Join(n.Home, ".op", "templates", name+".json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["software"], m["aliases"] = software, aliases
	b, _ = json.Marshal(m)
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

//go:embed testdata/TestTemplateUpdateOK.golden
var testTemplateUpdateOKGolden string

// TestTemplateUpdateOK: an edit of the definition on the chief is rebuilt by a node that holds the chief's copy and has an
// image of the template, and `op template update` rebuilds on the chief's own node only.
func TestTemplateUpdateOK(t *testing.T) {
	f := fx.Load(t)
	name := fx.Name(t, "optest-"+f.Run+"-tu")
	reg := t.TempDir()
	// A private chief and a node with no config of its own, on a registry of their own: nothing reaches op1 to op3.
	opc := f.StartNode(t, "op4", fx.NoJoin())
	if r := opc.Op(t, "node", "join", "--loop", reg, "--name", opc.Name); r.Exit != 0 {
		t.Fatalf("join %s: exit %d: %s%s", opc.Name, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { opc.Op(t, "template", "destroy", name) })
	opc.StartChief(t)
	opn := f.StartNode(t, "op4", fx.NoJoin(), fx.NoTool())
	if r := opn.Op(t, "node", "join", "--loop", reg, "--name", opn.Name); r.Exit != 0 {
		t.Fatalf("join %s: exit %d: %s%s", opn.Name, r.Exit, r.Stdout, r.Stderr)
	}
	for _, args := range [][]string{{"node", "add", opn.Name}, {"node", "set", opn.Name, "--isolation", "host", "--offers", "container=docker"}} {
		if r := opc.Op(t, args...); r.Exit != 0 {
			t.Fatalf("op %v on the chief: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
	}
	if r := opc.Op(t, "template", "create", name); r.Exit != 0 {
		t.Fatalf("create on the chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool { return opn.Op(t, "template", "show", name).Exit == 0 })
	// The node has an image of the template: that is what makes it a user of it.
	if r := opn.Op(t, "template", "build", name); r.Exit != 0 {
		t.Fatalf("build on the node: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	before := nodeDoc(t, opn, name)
	if before.BuiltAt == "" {
		t.Fatalf("the node has no build time after its build: %+v", before)
	}

	// The fake engine builds at once: the node's rebuild must land in a later second than its first, or built_at stays.
	fx.Eventually(t, 15*time.Second, func() bool { return time.Now().UTC().Truncate(time.Second).After(builtAt(t, before.BuiltAt)) })
	// Criterion 1: the change on the chief reaches the node by its pull, and the node rebuilds.
	if r := opc.Op(t, "template", "add", name, "git"); r.Exit != 0 {
		t.Fatalf("add on the chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	want := nodeDoc(t, opc, name)
	fx.Eventually(t, 60*time.Second, func() bool {
		r := opn.Op(t, "template", "show", name, "--json")
		var got struct {
			tmplDoc
			recipeDoc
		}
		return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &got) == nil &&
			got.has("git") && got.Recipe == want.Recipe && got.BuiltAt != before.BuiltAt
	})

	// Updating on the node that holds the copy, then a pull, leaves it pinned to the chief.
	if r := opn.Op(t, "template", "update", name); r.Exit != 0 {
		t.Fatalf("update on the node: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := opn.Op(t, "node", "jobs", "run", "sync"); r.Exit != 0 {
		t.Fatalf("sync on the node: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var top struct {
		Chief struct {
			State string `json:"state"`
			Node  string `json:"node"`
		} `json:"chief"`
	}
	tr := opn.Op(t, "node", "top", "--json")
	if tr.Exit != 0 || json.Unmarshal([]byte(tr.Stdout), &top) != nil || top.Chief.State != "synced" || top.Chief.Node != opc.Name {
		t.Fatalf("after the node's update and a pull: exit %d, chief.state %q, chief.node %q, want synced and %q", tr.Exit, top.Chief.State, top.Chief.Node, opc.Name)
	}

	// Criterion 2: update rebuilds on the chief's node only.
	r, d := update(t, opc, name)
	if r.Exit != 0 || len(d.Nodes) != 1 || !strings.Contains(d.Nodes[0].Node, opc.Name) {
		t.Fatalf("update: exit %d, want 0 with the chief's own entry only: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// destroy removes the update's record and lists it.
	record := filepath.Join(opc.Home, ".op", "templates", name+".nodes.json")
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("no %s after the update: %v", record, err)
	}
	dr := opc.Op(t, "template", "destroy", name, "--json")
	if dr.Exit != 0 || !strings.Contains(dr.Stdout, name+".nodes.json") {
		t.Fatalf("destroy: exit %d, want 0 with %s.nodes.json in files: %s%s", dr.Exit, name, dr.Stdout, dr.Stderr)
	}
	if _, err := os.Stat(record); err == nil {
		t.Fatalf("%s is still there after destroy", record)
	}

	// Floating template (git + agy): update twice moves revision and keeps the previous tag.
	fl := fx.Name(t, "optest-"+f.Run+"-fl")
	t.Cleanup(func() { opc.Op(t, "template", "destroy", fl) })
	if r := opc.Op(t, "template", "create", fl); r.Exit != 0 {
		t.Fatalf("create %s: exit %d: %s%s", fl, r.Exit, r.Stdout, r.Stderr)
	}
	if r := opc.Op(t, "template", "add", fl, "git", "agy"); r.Exit != 0 {
		t.Fatalf("add git agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r, _ := update(t, opc, fl); r.Exit != 0 {
		t.Fatalf("floating update 1: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	d1 := nodeDoc(t, opc, fl)
	fx.Eventually(t, 15*time.Second, func() bool { return time.Now().UTC().Truncate(time.Second).After(builtAt(t, d1.BuiltAt)) })
	if r, _ := update(t, opc, fl); r.Exit != 0 {
		t.Fatalf("floating update 2: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var s2 struct {
		Revision string   `json:"revision"`
		Image    string   `json:"image"`
		Images   []string `json:"images"`
	}
	sr := opc.Op(t, "template", "show", fl, "--json")
	if sr.Exit != 0 {
		t.Fatalf("show %s: exit %d: %s%s", fl, sr.Exit, sr.Stdout, sr.Stderr)
	}
	sr.JSON(t, &s2)
	if s2.Revision == d1.Revision || !slices.Contains(s2.Images, d1.Image) || !slices.Contains(s2.Images, s2.Image) {
		t.Fatalf("after 2nd floating update: rev1=%s rev2=%s images=%v", d1.Revision, s2.Revision, s2.Images)
	}
	if r := opc.Op(t, "template", "update", fl, "--no-cache"); r.Exit != 0 {
		t.Fatalf("floating update --no-cache: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if afterNC := nodeDoc(t, opc, fl); afterNC.Revision != s2.Revision {
		t.Fatalf("after --no-cache: revision %s, want unchanged %s", afterNC.Revision, s2.Revision)
	}
	// fl: the chief's builds only. The node rebuilds on its own sync, and which older image a prune removes, by tag or by id, depends on whether builds share a second.
	fx.Golden(t, testTemplateUpdateOKGolden, fx.EngineCalls(t, name, filepath.Join(opc.Home, ".op", "templates", fl+".Containerfile")), map[string]string{name: "<name>", fl: "<fl>", opc.Home: "<chief>", opn.Home: "<node>"})
}

func nodeDoc(t *testing.T, n *fx.Node, name string) (d struct {
	tmplDoc
	recipeDoc
}) {
	t.Helper()
	r := n.Op(t, "template", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("show on %s: exit %d: %s%s", n.Name, r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &d)
	return d
}

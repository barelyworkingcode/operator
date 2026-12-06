package template

// verb: template build
// owns: internal/cli/template/, internal/template/build.go, internal/template/containerfile.go, internal/container/

import (
	_ "embed"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestTemplateBuildOK.golden
var testTemplateBuildOKGolden string

func TestTemplateBuildOK(t *testing.T) {
	// The alias adds a row to the fixture chief's hosts.json.
	f := fx.Load(t)
	own := f.StartNode(t, "op4", fx.NoJoin())
	un := fx.Name(t, "optest-"+f.Run+"-bu")
	t.Cleanup(func() { own.Op(t, "template", "destroy", un) })
	own.MustOp(t, "template", "create", un)
	own.MustOp(t, "template", "build", un)
	first := nodeDoc(t, own, un)
	out, err := exec.Command("docker", "image", "inspect", "--format", "{{json .Config.Labels}}", first.Image).Output()
	if err != nil {
		t.Fatalf("inspect labels of %s: %v", first.Image, err)
	}
	var labels map[string]string
	if err := json.Unmarshal(out, &labels); err != nil {
		t.Fatalf("labels of %s: %v: %s", first.Image, err, out)
	}
	if labels["com.barelyworkingcode.op.recipe"] != first.Recipe || labels["com.barelyworkingcode.op.built"] == "" || first.BuiltAt == "" {
		t.Fatalf("labels %v, show %+v: want the recipe label equal to show's recipe and both built times set", labels, first)
	}
	// An update rebuilds with no layer cache, so the build time moves even though the recipe does not.
	imageID := func() string {
		t.Helper()
		out, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", nodeDoc(t, own, un).Image).Output()
		if err != nil {
			t.Fatalf("inspect the image of %s: %v", un, err)
		}
		return strings.TrimSpace(string(out))
	}
	first1 := imageID()
	built, err := time.Parse(time.RFC3339, first.BuiltAt)
	if err != nil {
		t.Fatalf("built_at %q: %v", first.BuiltAt, err)
	}
	fx.Eventually(t, 15*time.Second, func() bool { return time.Now().UTC().Truncate(time.Second).After(built) })
	own.MustOp(t, "template", "update", un)
	if again := nodeDoc(t, own, un); again.Recipe != first.Recipe || again.BuiltAt == first.BuiltAt {
		t.Fatalf("after update: recipe %q built_at %q, before %q %q: want the same recipe and a new build time", again.Recipe, again.BuiltAt, first.Recipe, first.BuiltAt)
	}
	// A7: an image carries the node id and the template name. C1: a second update keeps the previous image and removes the one before.
	nodeID, err := os.ReadFile(filepath.Join(own.Home, ".op", "authz", "node.id"))
	if err != nil {
		t.Fatal(err)
	}
	labelOut, err := exec.Command("docker", "image", "inspect", "--format", "{{json .Config.Labels}}", nodeDoc(t, own, un).Image).Output()
	if err != nil {
		t.Fatal(err)
	}
	var ownLabels map[string]string
	if err := json.Unmarshal(labelOut, &ownLabels); err != nil {
		t.Fatalf("labels: %v: %s", err, labelOut)
	}
	if ownLabels["com.barelyworkingcode.op.built-by"] != strings.TrimSpace(string(nodeID)) || ownLabels["com.barelyworkingcode.op.template"] != un {
		t.Fatalf("image labels %v, want built-by %s and template %s", ownLabels, nodeID, un)
	}
	second := imageID()
	fx.Eventually(t, 15*time.Second, func() bool {
		return time.Now().UTC().Truncate(time.Second).After(builtAt(t, nodeDoc(t, own, un).BuiltAt))
	})
	own.MustOp(t, "template", "update", un)
	if exec.Command("docker", "image", "inspect", first1).Run() == nil || exec.Command("docker", "image", "inspect", second).Run() != nil {
		t.Fatalf("after the second update: first image %s should be gone and %s kept", first1, second)
	}
	op1, op2 := f.Node(0), f.Node(1)
	alias := f.StartNode(t, "lab").Name
	op1.MustOp(t, "node", "set", alias, "--tailnet-name", op2.Name)
	remote := fx.Name(t, "optest-"+f.Run+"-host")
	t.Cleanup(func() { op1.Op(t, "template", "destroy", remote) })
	op1.MustOp(t, "template", "create", remote)
	var builtDoc updateDoc
	r := op1.MustOpJSON(t, &builtDoc, "template", "build", remote, "--json")
	states := make(map[string]string)
	for _, leg := range builtDoc.Nodes {
		states[leg.Node] = leg.State
	}
	if want := map[string]string{op2.Name: "updated", f.Node(2).Name: "updated", alias: "updated"}; len(builtDoc.Nodes) != len(want) || !maps.Equal(states, want) {
		t.Fatalf("template build: got %s, want one updated result per row %v", r.Stdout, want)
	}
	var remoteShow struct {
		Built bool `json:"built"`
	}
	sr := op2.MustOpJSON(t, &remoteShow, "template", "show", remote, "--json")
	if !remoteShow.Built {
		t.Fatalf("template show on %s after chief build: built=false: %s", op2.Name, sr.Stdout)
	}
	fx.Golden(t, testTemplateBuildOKGolden, fx.EngineCalls(t, un, remote, first1), map[string]string{un: "<un>", remote: "<remote>", own.Home: "<own>"})
	own.StartChief(t)
	var empty updateDoc
	r = own.MustOpJSON(t, &empty, "container", "ls", "--json")
	if empty.Nodes == nil || len(empty.Nodes) != 0 {
		t.Fatalf("container ls with no rows: %s%s", r.Stdout, r.Stderr)
	}
	if err := os.WriteFile(filepath.Join(own.Home, ".op", "hosts.json"), []byte(`{"hosts":[{"name":"lab2","kind":"node","node":{}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"template", "build", un}, {"container", "ls"}} {
		r := own.Op(t, args...)
		if output := r.Stdout + r.Stderr; r.Exit != 1 || !strings.Contains(output, "lab2 skipped (offline)") || !strings.Contains(output, "no container node answered") {
			t.Fatalf("op %v with all rows offline: exit %d: %s", args, r.Exit, output)
		}
		r = own.Op(t, append(args, "--json")...)
		var offline updateDoc
		r.JSON(t, &offline)
		if r.Exit != 1 || len(offline.Nodes) != 1 || offline.Nodes[0].Node != "lab2" || offline.Nodes[0].State != "skipped" {
			t.Fatalf("op %v with all rows offline: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
	}
}

func builtAt(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("built_at %q: %v", s, err)
	}
	return v
}

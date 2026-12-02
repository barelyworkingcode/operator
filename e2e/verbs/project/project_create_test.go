// Package project holds the verb tests of internal/cli/project (create, set, launch, ask, ls, show, rm).
package project

// verb: project create
// owns: internal/cli/project/project.go, internal/project/

import (
	"bytes"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type binding struct {
	Secret string `json:"secret"`
	Env    string `json:"env"`
}

type record struct {
	Name     string    `json:"name"`
	Scope    string    `json:"scope"`
	Node     string    `json:"node"`
	Nodes    []string  `json:"nodes"`
	Dir      string    `json:"dir"`
	Tool     string    `json:"tool"`
	Config   string    `json:"config"`
	Adapter  string    `json:"adapter"`
	Bindings []binding `json:"bindings"`
}

// addSecret stores a fake secret on the node; the value goes in on stdin and is never printed.
func addSecret(t *testing.T, n *fx.Node, name, value string) {
	t.Helper()
	cred, err := os.ReadFile(n.Credential)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(fx.Bin("op"), "secret", "add", name)
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+strings.TrimSpace(string(cred)), "OP_SESSION=")
	c.Stdin = strings.NewReader(value + "\n")
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Run(); err != nil {
		t.Fatalf("secret add %s: %v", name, err)
	}
	t.Cleanup(func() { n.Op(t, "secret", "rm", name, "--yes") })
}

// create makes a project on the node and removes it when the test ends.
func create(t *testing.T, n *fx.Node, name string, args ...string) {
	t.Helper()
	a := []string{"project", "create", name}
	if !slices.Contains(args, "--scope") {
		a = append(a, "--scope", "local")
	}
	a = append(a, args...)
	if r := n.Op(t, a...); r.Exit != 0 {
		t.Fatalf("project create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "project", "rm", name) })
}

func show(t *testing.T, n *fx.Node, name string) record {
	t.Helper()
	r := n.Op(t, "project", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("project show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Project record `json:"project"`
	}
	r.JSON(t, &doc)
	return doc.Project
}

// toolWithConfigs records a stand-in tool with the named configurations on the node and removes it when the test ends.
func toolWithConfigs(t *testing.T, n *fx.Node, configs ...string) string {
	t.Helper()
	tool := fx.Name(t, "pct")
	if r := n.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "tool", "rm", "local", tool) })
	for _, c := range configs {
		if r := n.Op(t, "tool", "config", "add", tool, c); r.Exit != 0 {
			t.Fatalf("config add %s: exit %d: %s%s", c, r.Exit, r.Stdout, r.Stderr)
		}
	}
	return tool
}

func TestProjectCreateOK(t *testing.T) {
	// Serial: the secret store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name, sec, dir := fx.Name(t, "pc"), fx.Name(t, "pcs"), t.TempDir()
	addSecret(t, op1, sec, fx.Name(t, "optest-fake"))
	create(t, op1, name, "--dir", dir, "--tool", "claude", "--secret", sec+"=env:PC_VAR")
	got := show(t, op1, name)
	if got.Scope != "local" || got.Node != op1.Name || got.Dir != dir || got.Tool != "claude" || len(got.Bindings) != 1 || got.Bindings[0] != (binding{sec, "PC_VAR"}) {
		t.Fatalf("project show: %+v", got)
	}
	gname, lname := fx.Name(t, "pcg"), fx.Name(t, "pcl")
	create(t, op1, gname, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", "claude", "--nodes", "op2")
	if g := show(t, op1, gname); g.Scope != "global" || g.Dir != "" || !slices.Equal(g.Nodes, []string{"op2"}) {
		t.Fatalf("global project show: %+v", g)
	}
	create(t, op1, lname, "--scope", "local", "--node", "op2", "--dir", "~/lp", "--tool", "claude")
	if l := show(t, op1, lname); l.Scope != "local" || l.Node != "op2" {
		t.Fatalf("local project show: %+v", l)
	}
	// Criterion 7.1: create records the configuration, set changes it, and --config "" clears it.
	tool := toolWithConfigs(t, op1, "anthropic", "ubuntu")
	cfg := fx.Name(t, "pcc")
	create(t, op1, cfg, "--dir", t.TempDir(), "--tool", tool, "--config", "anthropic")
	if got := show(t, op1, cfg); got.Config != "anthropic" {
		t.Fatalf("project show config %q, want anthropic", got.Config)
	}
	for _, c := range []struct{ set, want string }{{"ubuntu", "ubuntu"}, {"", ""}} {
		if r := op1.Op(t, "project", "set", cfg, "--config", c.set); r.Exit != 0 {
			t.Fatalf("project set --config %q: exit %d: %s%s", c.set, r.Exit, r.Stdout, r.Stderr)
		}
		if got := show(t, op1, cfg); got.Config != c.want {
			t.Fatalf("after set --config %q the project shows %q", c.set, got.Config)
		}
	}
	// Criterion 3.1: a container project takes --config at create and set, as a node project does.
	cont := fx.Name(t, "pcd")
	create(t, op1, cont, "--dir", t.TempDir(), "--tool", tool, "--mode", "ephemeral", "--config", "anthropic")
	if got := show(t, op1, cont); got.Config != "anthropic" {
		t.Fatalf("container project show config %q, want anthropic", got.Config)
	}
	if r := op1.Op(t, "project", "set", cont, "--config", "ubuntu"); r.Exit != 0 {
		t.Fatalf("container project set --config: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, cont); got.Config != "ubuntu" {
		t.Fatalf("after set the container project shows %q, want ubuntu", got.Config)
	}
	projectCreateAgy(t, op1)
}

// projectCreateAgy verifies project create/set accept --tool agy without --adapter and --adapter agy on a free tool name.
func projectCreateAgy(t *testing.T, op1 *fx.Node) {
	t.Helper()
	agyProj := fx.Name(t, "pca")
	create(t, op1, agyProj, "--dir", t.TempDir(), "--tool", "agy", "--mode", "ephemeral")
	if got := show(t, op1, agyProj); got.Tool != "agy" || got.Adapter != "" {
		t.Fatalf("project create --tool agy: %+v", got)
	}
	agyFree, freeTool := fx.Name(t, "pcaf"), fx.Name(t, "tfree")
	create(t, op1, agyFree, "--dir", t.TempDir(), "--tool", freeTool, "--mode", "ephemeral", "--adapter", "agy")
	if got := show(t, op1, agyFree); got.Tool != freeTool || got.Adapter != "agy" {
		t.Fatalf("project create --adapter agy: %+v", got)
	}
	if r := op1.Op(t, "project", "set", agyFree, "--adapter", "claude"); r.Exit != 0 {
		t.Fatalf("project set --adapter claude: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "set", agyFree, "--adapter", "agy"); r.Exit != 0 {
		t.Fatalf("project set --adapter agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, agyFree); got.Adapter != "agy" {
		t.Fatalf("after project set --adapter agy: adapter %q, want agy", got.Adapter)
	}
}

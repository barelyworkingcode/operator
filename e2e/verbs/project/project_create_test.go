// Package project holds the verb tests of internal/cli/project (create, set, launch, ask, ls, show, rm).
package project

// verb: project create
// owns: internal/cli/project/project.go, internal/project/

import (
	"slices"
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

// create makes a project on the node and removes it when the test ends.
func create(t *testing.T, n *fx.Node, name string, args ...string) {
	t.Helper()
	a := []string{"project", "create", name}
	if !slices.Contains(args, "--scope") {
		a = append(a, "--scope", "local")
	}
	a = append(a, args...)
	n.MustOp(t, a...)
	t.Cleanup(func() { n.Op(t, "project", "rm", name) })
}

func show(t *testing.T, n *fx.Node, name string) record {
	t.Helper()
	var doc struct {
		Project record `json:"project"`
	}
	n.MustOpJSON(t, &doc, "project", "show", name, "--json")
	return doc.Project
}

// toolWithConfigs records a stand-in tool with the named configurations on the node and removes it when the test ends.
func toolWithConfigs(t *testing.T, n *fx.Node, configs ...string) string {
	t.Helper()
	tool := fx.Name(t, "pct")
	n.AddTool(t, "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin)
	for _, c := range configs {
		n.MustOp(t, "tool", "config", "add", tool, c)
	}
	return tool
}

func TestProjectCreateOK(t *testing.T) {
	// Serial: the secret store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name, sec, dir := fx.Name(t, "pc"), fx.Name(t, "pcs"), t.TempDir()
	op1.AddSecret(t, sec, fx.Name(t, "optest-fake"))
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
		op1.MustOp(t, "project", "set", cfg, "--config", c.set)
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
	op1.MustOp(t, "project", "set", cont, "--config", "ubuntu")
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
	op1.MustOp(t, "project", "set", agyFree, "--adapter", "claude")
	op1.MustOp(t, "project", "set", agyFree, "--adapter", "agy")
	if got := show(t, op1, agyFree); got.Adapter != "agy" {
		t.Fatalf("after project set --adapter agy: adapter %q, want agy", got.Adapter)
	}
}

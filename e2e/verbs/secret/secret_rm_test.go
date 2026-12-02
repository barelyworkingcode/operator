package secret

// verb: secret rm
// owns: internal/cli/secret/secret.go, internal/secret/

import (
	"slices"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestSecretRmOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "srm")
	if r := opIn(t, op1, fake(t), nil, "secret", "add", name); r.Exit != 0 {
		t.Fatalf("add: exit %d: %s", r.Exit, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "container", "set", "local", "--no-secret", name) })
	if r := op1.Op(t, "container", "set", "local", "--secret", name+"=env:OPTEST_SRM"); r.Exit != 0 {
		t.Fatalf("container set local: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op1.Op(t, "secret", "rm", name, "--yes", "--json")
	if r.Exit != 0 {
		t.Fatalf("rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var rm struct {
		Removed string   `json:"removed"`
		Unbound []string `json:"unbound"`
	}
	r.JSON(t, &rm)
	if rm.Removed != name || !slices.Contains(rm.Unbound, "local") {
		t.Fatalf("rm json: %+v, want removed=%q unbound containing local", rm, name)
	}
	r = op1.Op(t, "container", "show", "local", "--json")
	if r.Exit != 0 {
		t.Fatalf("container show local: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var shown struct {
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	}
	r.JSON(t, &shown)
	for _, s := range shown.Secrets {
		if s.Name == name {
			t.Fatalf("container show local still lists %s: %s", name, r.Stdout)
		}
	}
	if m, _ := list(t, op1); len(m[name].Name) != 0 {
		t.Fatalf("%s is still in secret ls", name)
	}
}

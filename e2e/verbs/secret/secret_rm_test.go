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
	op1.MustOpStdin(t, fake(t), "secret", "add", name)
	t.Cleanup(func() { op1.Op(t, "container", "set", "local", "--no-secret", name) })
	op1.MustOp(t, "container", "set", "local", "--secret", name+"=env:OPTEST_SRM")
	var rm struct {
		Removed string   `json:"removed"`
		Unbound []string `json:"unbound"`
	}
	op1.MustOpJSON(t, &rm, "secret", "rm", name, "--yes", "--json")
	if rm.Removed != name || !slices.Contains(rm.Unbound, "local") {
		t.Fatalf("rm json: %+v, want removed=%q unbound containing local", rm, name)
	}
	var shown struct {
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	}
	r := op1.MustOpJSON(t, &shown, "container", "show", "local", "--json")
	for _, s := range shown.Secrets {
		if s.Name == name {
			t.Fatalf("container show local still lists %s: %s", name, r.Stdout)
		}
	}
	if m, _ := list(t, op1); len(m[name].Name) != 0 {
		t.Fatalf("%s is still in secret ls", name)
	}
}

package secret

// verb: secret ls
// owns: internal/cli/secret/secret.go, internal/secret/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestSecretLsOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name, v := fx.Name(t, "sls"), fake(t)
	if r := opIn(t, op1, v, nil, "secret", "add", name); r.Exit != 0 {
		t.Fatalf("add: exit %d: %s", r.Exit, r.Stderr)
	}
	r := op1.Op(t, "secret", "ls")
	if r.Exit != 0 || !strings.Contains(r.Stdout, name) {
		t.Fatalf("secret ls: exit %d, name missing", r.Exit)
	}
	noValue(t, v, r)
	m, out := list(t, op1)
	if m[name].Bindings == nil && !strings.Contains(out, `"bindings"`) {
		t.Fatal("--json has no bindings field")
	}
	noValue(t, v, fx.Result{Stdout: out})
}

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
	op1.MustOpStdin(t, v, "secret", "add", name)
	r := op1.MustOp(t, "secret", "ls")
	if !strings.Contains(r.Stdout, name) {
		t.Fatalf("secret ls: name missing: %s", r.Stdout)
	}
	noValue(t, v, r)
	m, out := list(t, op1)
	if m[name].Bindings == nil && !strings.Contains(out, `"bindings"`) {
		t.Fatal("--json has no bindings field")
	}
	noValue(t, v, fx.Result{Stdout: out})
}

package secret

// verb: secret add
// owns: internal/cli/secret/secret.go, internal/cli/vault/secret.go, internal/secret/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: op secret replace was the way to overwrite a secret; the same path is now secret add --replace (moved from TestSecretReplaceOK).
func TestSecretAddReplaceOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name, v := fx.Name(t, "srep"), fake(t)
	op1.MustOpStdin(t, v, "secret", "add", name)
	if m, _ := list(t, op1); m[name].ReplacedAt != nil {
		t.Fatal("replaced_at is set before a replace")
	}
	r := op1.MustOpStdin(t, v+"-new", "secret", "add", name, "--replace")
	m, out := list(t, op1)
	if m[name].ReplacedAt == nil {
		t.Fatal("replaced_at is still null after a replace")
	}
	noValue(t, v, r, fx.Result{Stdout: out})
	t.Run("chief", func(t *testing.T) {
		op1.WaitState(t, "chief", "idle")
		p := op1.AsSessionStartIn(t, "chief", v+"-chief\n", "secret", "add", name, "--replace")
		id := op1.WaitAsk(t, "chief", "op secret add")
		op1.MustOp(t, "owner", "approve", id)
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's secret add --replace after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
}

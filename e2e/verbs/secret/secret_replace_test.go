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
	if r := opIn(t, op1, v, nil, "secret", "add", name); r.Exit != 0 {
		t.Fatalf("add: exit %d: %s", r.Exit, r.Stderr)
	}
	if m, _ := list(t, op1); m[name].ReplacedAt != nil {
		t.Fatal("replaced_at is set before a replace")
	}
	r := opIn(t, op1, v+"-new", nil, "secret", "add", name, "--replace")
	if r.Exit != 0 {
		t.Fatalf("replace: exit %d: %s", r.Exit, r.Stderr)
	}
	m, out := list(t, op1)
	if m[name].ReplacedAt == nil {
		t.Fatal("replaced_at is still null after a replace")
	}
	noValue(t, v, r, fx.Result{Stdout: out})
	t.Run("chief", func(t *testing.T) {
		op1.WaitState(t, "chief", "idle")
		p := op1.AsSessionStartIn(t, "chief", v+"-chief\n", "secret", "add", name, "--replace")
		id := op1.WaitAsk(t, "chief", "op secret add")
		if r := op1.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's secret add --replace after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
}

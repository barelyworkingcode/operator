package host

// verb: container set
// owns: internal/cli/host/host_secret.go, internal/cli/vault/host_secret.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestContainerSetOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n, name := stubHost(t, f, nil)
	secret := fx.Name(t, "hs")
	t.Cleanup(func() { n.Op(t, "secret", "rm", secret, "--yes") })
	if r := n.OpStdin(t, "optest-fake-value\n", "secret", "add", secret); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "set", name, "--secret", secret); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := n.Op(t, "container", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("container show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	}
	r.JSON(t, &d)
	if len(d.Secrets) != 1 || d.Secrets[0].Name != secret {
		t.Fatalf("container show secrets: %s", r.Stdout)
	}

	// --no-secret drops the binding, repeats with --secret in one call, and leaves the secret in the store.
	other := fx.Name(t, "hs2")
	t.Cleanup(func() { n.Op(t, "secret", "rm", other, "--yes") })
	if r := n.OpStdin(t, "optest-fake-value\n", "secret", "add", other); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r = n.Op(t, "container", "set", name, "--secret", other, "--no-secret", secret, "--json")
	if r.Exit != 0 {
		t.Fatalf("container set --secret --no-secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &d)
	if len(d.Secrets) != 1 || d.Secrets[0].Name != other {
		t.Fatalf("after --secret %s --no-secret %s: %s", other, secret, r.Stdout)
	}
	// A refused call changes nothing: the unstored bind refuses the call before the drop.
	if r := n.Op(t, "container", "set", name, "--no-secret", other, "--secret", fx.Name(t, "hs-unstored")); r.Exit == 0 {
		t.Fatalf("container set with an unstored secret: exit 0")
	}
	r = n.Op(t, "container", "show", name, "--json")
	r.JSON(t, &d)
	if len(d.Secrets) != 1 || d.Secrets[0].Name != other {
		t.Fatalf("a refused container set changed the bindings: %s", r.Stdout)
	}
	if r := n.Op(t, "container", "set", name, "--no-secret", other, "--no-secret", "never-bound"); r.Exit != 0 {
		t.Fatalf("container set --no-secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r = n.Op(t, "container", "show", name, "--json")
	r.JSON(t, &d)
	if len(d.Secrets) != 0 {
		t.Fatalf("container show after --no-secret: %s", r.Stdout)
	}
	if ls := n.Op(t, "secret", "ls"); !strings.Contains(ls.Stdout, secret) || !strings.Contains(ls.Stdout, other) {
		t.Fatalf("secret ls lost a secret after unbinding: %s", ls.Stdout)
	}
}

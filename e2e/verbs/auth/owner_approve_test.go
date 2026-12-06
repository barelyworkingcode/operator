package auth

// verb: owner approve
// owns: internal/cli/auth/approve.go, internal/owner/ask.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type askList struct {
	Asks []struct {
		ID      string `json:"id"`
		Session string `json:"session"`
		Command string `json:"command"`
	} `json:"asks"`
}

func TestOwnerApproveOK(t *testing.T) {
	// The chief of op1 runs the commands, so no t.Parallel.
	op1 := fx.Load(t).Node(0)
	op1.WaitState(t, "chief", "idle")
	t.Run("recovery", func(t *testing.T) {
		p := op1.AsSessionStart(t, "chief", "owner", "recovery", "--new", "--json")
		id := op1.WaitAsk(t, "chief", "op owner recovery")
		op1.MustOp(t, "owner", "approve", id)
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's passkey recovery after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
	t.Run("own", func(t *testing.T) {
		p := op1.AsSessionStart(t, "chief", "owner", "recovery", "--new", "--json")
		id := op1.WaitAsk(t, "chief", "op owner recovery")
		if r := op1.AsSessionStart(t, "chief", "owner", "approve", id).Wait(t); r.Exit != 13 {
			t.Fatalf("the chief's yes to its own ask: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		op1.MustOp(t, "owner", "approve", id)
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's passkey recovery after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
	t.Run("routine", func(t *testing.T) {
		name := fx.Name(t, "apr")
		op1.MustOp(t, "project", "create", name, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
		t.Cleanup(func() { op1.Op(t, "project", "rm", name) })
		if r := op1.AsSessionStart(t, "chief", "project", "set", name, "--dir", t.TempDir()).Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's project set: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var doc askList
		op1.MustOpJSON(t, &doc, "owner", "approve", "--json")
		for _, a := range doc.Asks {
			if a.Session == "chief" {
				t.Fatalf("the chief's project set left an ask for the owner: %+v", a)
			}
		}
	})
}

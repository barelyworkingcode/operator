package auth

// verb: owner recovery
// owns: internal/cli/auth/passkey.go, internal/owner/recovery.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestOwnerRecoveryOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "pkrec")
	r := n.Op(t, "owner", "recovery", "--new", "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s", r.Exit, r.Stderr)
	}
	var doc struct {
		RecoveryCode string `json:"recovery_code"`
	}
	r.JSON(t, &doc)
	if len(doc.RecoveryCode) == 0 {
		t.Fatal("recovery_code is empty")
	}
}

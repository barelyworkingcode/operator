package auth

// verb: owner recovery
// owns: internal/cli/auth/passkey.go, internal/owner/recovery.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestOwnerRecoveryOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "pkrec", fx.NoJoin())
	var doc struct {
		RecoveryCode string `json:"recovery_code"`
	}
	n.MustOpJSON(t, &doc, "owner", "recovery", "--new", "--json")
	if len(doc.RecoveryCode) == 0 {
		t.Fatal("recovery_code is empty")
	}
}

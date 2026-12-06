package auth

// verb: owner status
// owns: internal/cli/auth/owner.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestOwnerStatusOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	var st struct {
		LoggedIn bool `json:"logged_in"`
	}
	r := op1.MustOpJSON(t, &st, "owner", "status", "--json")
	if !st.LoggedIn {
		t.Fatalf("owner status: logged_in is false for the fixture's owner: %s", r.Stdout)
	}
}

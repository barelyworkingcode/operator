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
	r := op1.Op(t, "owner", "status", "--json")
	if r.Exit != 0 {
		t.Fatalf("owner status: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var st struct {
		LoggedIn bool `json:"logged_in"`
	}
	r.JSON(t, &st)
	if !st.LoggedIn {
		t.Fatalf("owner status: logged_in is false for the fixture's owner: %s", r.Stdout)
	}
}

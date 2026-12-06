package page

// verb: page apps rm
// owns: internal/cli/page/, internal/page/

import (
	"strings"
	"testing"
)

func TestPageAppsRmOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	startChief(t, n)
	seedApp(t, n)
	if out := n.MustOp(t, "page", "apps", "rm", appID).Stdout; !strings.Contains(out, "removed "+appID) {
		t.Fatalf("op page apps rm = %q", out)
	}
	if out := n.MustOp(t, "page", "apps").Stdout; !strings.Contains(out, "no paired apps") {
		t.Fatalf("op page apps after rm = %q", out)
	}
}

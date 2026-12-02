package page

// verb: page focus
// owns: internal/cli/page/, internal/page/

import "testing"

func TestPageFocusOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	startChief(t, n)
	w := n.Session(t)
	r := n.AsWorker(t, "chief", "page", "focus", w)
	if r.Exit != 0 {
		t.Fatalf("page focus: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
